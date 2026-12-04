package eval

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// A driver learns which repeat it runs, so a vote can seed each repeat
// differently (#20).
func TestADriverSeesWhichRepeatItRuns(t *testing.T) {
	var mu sync.Mutex
	var runs []int
	drive := func(ctx context.Context, cfg agent.RunnerConfig, s Scenario) ([]Result, error) {
		mu.Lock()
		runs = append(runs, RunOf(ctx))
		mu.Unlock()
		return RunScenario(ctx, cfg, s)
	}
	s := Suite{
		Config:  agent.RunnerConfig{Provider: sequence("right")},
		Cases:   []SuiteCase{Single(Case{Name: "a", Input: "q"}, ExactMatch("right"))},
		Driver:  drive,
		Repeats: 3,
	}
	s.Run(context.Background())
	if !slices.Equal(runs, []int{0, 1, 2}) {
		t.Fatalf("the driver saw runs %v, want 0 1 2", runs)
	}
	if got := RunOf(context.Background()); got != 0 {
		t.Errorf("RunOf outside a suite = %d, want 0", got)
	}
}

// counting answers "right" and counts its calls.
type counting struct {
	mu sync.Mutex
	n  int
}

func (p *counting) turn() chakratest.StubTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	return chakratest.StubTurn{Text: "right", FinishReason: "length",
		Logprobs: []agent.TokenLogprob{{Token: "ri", Logprob: -0.5}, {Token: "ght", Logprob: -0.1}}}
}

func (p *counting) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(p.turn()).Stream(ctx, req)
}

func (p *counting) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return chakratest.NewStubProvider(p.turn()).Generate(ctx, req)
}

// A ladder run with a journal writes each finished case. A second run over
// the same journal reads them back and runs only what's missing, so a
// stopped calibration picks up where it stopped (#444).
func TestAJournalResumesARun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	ladder := Ladder{
		Name:  "r",
		Steps: []Step{{Name: "one"}, {Name: "two"}},
		Cases: []SuiteCase{
			Single(Case{Name: "a", Input: "q"}, ExactMatch("right")),
			Single(Case{Name: "b", Input: "q"}, ExactMatch("right")),
		},
	}
	run := func(p agent.Provider, repeats int) LadderReport {
		t.Helper()
		j, err := OpenJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		r := ladder.Run(context.Background(), Suite{Config: agent.RunnerConfig{Provider: p}, ModelName: "m", Repeats: repeats, Journal: j})
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		return r
	}

	first := &counting{}
	run(first, 2)
	if first.n != 8 {
		t.Fatalf("the first run made %d calls, want 8 (2 steps, 2 cases, 2 repeats)", first.n)
	}

	// The same run again makes no calls. A third repeat runs only its own
	// cases, and the report still holds all three.
	again := &counting{}
	r := run(again, 3)
	if again.n != 4 {
		t.Fatalf("the resumed run made %d calls, want 4 (the third repeat only)", again.n)
	}
	for _, s := range r.Steps {
		if s.Report.Total != 6 || s.Report.Passed != 6 {
			t.Errorf("%s: %d/%d passed, want 6/6", s.Step, s.Report.Passed, s.Report.Total)
		}
		for _, c := range s.Report.Cases {
			if c.FinishReason != "length" {
				t.Errorf("%s run %d case %s: finish reason %q survived the journal as %q", s.Step, c.Run, c.Case, "length", c.FinishReason)
			}
			if c.Logprobs.Tokens != 2 || c.Logprobs.Min != -0.5 {
				t.Errorf("%s run %d case %s: logprob stats survived the journal as %+v, want 2 tokens with min -0.5", s.Step, c.Run, c.Case, c.Logprobs)
			}
		}
	}

	read, err := ReadJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 12 || read[JournalKey{Model: "m", Step: "two", Run: 2, Case: 1, Name: "b"}].Logprobs.Tokens != 2 {
		t.Errorf("ReadJournal read %d runs, want 12 with their logprob stats", len(read))
	}

	// Another model's runs don't count as done.
	other := &counting{}
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	ladder.Run(context.Background(), Suite{Config: agent.RunnerConfig{Provider: other}, ModelName: "n", Journal: j})
	j.Close()
	if other.n != 4 {
		t.Errorf("model n made %d calls, want 4: model m's runs aren't its own", other.n)
	}
}

// A journal line that doesn't parse, such as the half-written last line of
// a killed run, is skipped. Its case runs again.
func TestAJournalSkipsAHalfWrittenLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	k := JournalKey{Model: "m", Step: "one", Case: 0, Name: "a"}
	if err := j.Record(k, CaseReport{Case: "a", Pass: true}); err != nil {
		t.Fatal(err)
	}
	j.Close()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"key":{"model":"m","step":"one","case":1`)
	f.Close()

	j, err = OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := j.Done(k); !ok || !r.Pass {
		t.Errorf("case a: %+v %v, want its passing report", r, ok)
	}
	kb := JournalKey{Model: "m", Step: "one", Case: 1, Name: "b"}
	if _, ok := j.Done(kb); ok {
		t.Error("case b's half-written line counted as done")
	}

	// b's rerun goes on a line of its own, so the next open reads it.
	if err := j.Record(kb, CaseReport{Case: "b", Pass: true}); err != nil {
		t.Fatal(err)
	}
	j.Close()
	j, err = OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := j.Done(kb); !ok {
		t.Error("case b's rerun was lost, appended to the half-written line")
	}
}
