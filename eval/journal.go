package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

// runKey carries the repeat a case runs as, for RunOf.
type runKey struct{}

// RunOf is the repeat a Suite is running, counting from 0, as CaseReport.Run
// records it. A Driver reads it from its ctx. It is 0 outside a suite.
//
// A driver that seeds its own samples needs it. Consensus seeds its draws
// from 0 by default, so every repeat would draw the same samples on a
// provider that honours the seed, and a ladder's spread would come out zero
// (#20). Offsetting the seeds by RunOf(ctx) gives each repeat its own.
func RunOf(ctx context.Context) int {
	run, _ := ctx.Value(runKey{}).(int)
	return run
}

// JournalKey names one run of one case. A ladder step and a model each get
// their own runs, so a journal can hold a whole ladder on several models.
type JournalKey struct {
	// Model is Suite.ModelName.
	Model string `json:"model"`
	// Step is the ladder step's name, empty for a Suite run on its own.
	Step string `json:"step"`
	// Run is the repeat, as CaseReport.Run.
	Run int `json:"run"`
	// Case is the case's index in Suite.Cases, and Name is its scenario's
	// name. Both must match, so a reordered or edited case list doesn't
	// pick up another case's result.
	Case int    `json:"case"`
	Name string `json:"name"`
}

// Journal keeps each finished case's report, so a stopped run can resume
// without running those cases again (#444). Suite.Journal calls Done
// before each case, and Record after one finishes. Both can be called from
// several goroutines when Suite.Concurrency is above 1.
//
// A journal doesn't know what the cases ran with. A result recorded before
// a change to the prompt, the model or the code still counts as done. So
// start a new journal after any such change.
type Journal interface {
	// Done returns the report a finished run left under k, if any.
	Done(k JournalKey) (CaseReport, bool)
	// Record keeps r under k.
	Record(k JournalKey, r CaseReport) error
}

// FileJournal is a Journal in a JSONL file, one finished case per line,
// appended as each case finishes.
type FileJournal struct {
	mu   sync.Mutex
	f    *os.File
	done map[JournalKey]CaseReport
	err  error
}

type journalLine struct {
	Key    JournalKey `json:"key"`
	Report CaseReport `json:"report"`
}

// OpenJournal opens the journal at path, creating it when it doesn't
// exist, and reads the runs already in it. A line that doesn't parse is
// skipped, so a run killed halfway through a write loses only that case.
// Close it when the run ends.
func OpenJournal(path string) (*FileJournal, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("eval: journal: %w", err)
	}
	j := &FileJournal{done: parseJournal(raw)}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("eval: journal: %w", err)
	}
	// End a half-written last line, so the next record starts a line of
	// its own.
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		if _, err := f.WriteString("\n"); err != nil {
			f.Close()
			return nil, fmt.Errorf("eval: journal: %w", err)
		}
	}
	j.f = f
	return j, nil
}

// ReadJournal reads the runs a journal at path holds, without opening it
// for writing. A tool that studies a finished run uses it, such as a sweep
// that replays a confidence threshold over the cases (#467). A line that
// doesn't parse is skipped, as OpenJournal skips it.
func ReadJournal(path string) (map[JournalKey]CaseReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("eval: journal: %w", err)
	}
	return parseJournal(raw), nil
}

func parseJournal(raw []byte) map[JournalKey]CaseReport {
	done := map[JournalKey]CaseReport{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<26)
	for sc.Scan() {
		var l journalLine
		if json.Unmarshal(sc.Bytes(), &l) == nil {
			done[l.Key] = l.Report
		}
	}
	return done
}

// Done returns the report recorded under k, if any.
func (j *FileJournal) Done(k JournalKey) (CaseReport, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, ok := j.done[k]
	return r, ok
}

// Record appends r under k. After a failed write, the journal stops
// writing, and Record and Close return that first error.
func (j *FileJournal) Record(k JournalKey, r CaseReport) error {
	line, err := json.Marshal(journalLine{Key: k, Report: r})
	if err != nil {
		return fmt.Errorf("eval: journal: %w", err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return j.err
	}
	if _, err := j.f.Write(append(line, '\n')); err != nil {
		j.err = fmt.Errorf("eval: journal: %w", err)
		return j.err
	}
	j.done[k] = r
	return nil
}

// Close closes the file. It returns the first write error, if any, so a
// caller learns that some runs weren't kept.
func (j *FileJournal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	cerr := j.f.Close()
	if j.err != nil {
		return j.err
	}
	return cerr
}
