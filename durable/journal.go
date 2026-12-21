package durable

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// EntryKind says what an Entry records.
type EntryKind string

const (
	// EntryStart opens a journal. Name is the registered workflow, Version is
	// the version it was registered with, and Value is the workflow's input.
	EntryStart EntryKind = "start"
	// EntryStep records a finished step. Name is the step's name, and Value or
	// Error is its outcome. An error is recorded too, so a replay returns the
	// same error instead of running the step again.
	EntryStep EntryKind = "step"
	// EntrySignal records a signal sent to the workflow. Name is the signal,
	// and Value is its payload.
	EntrySignal EntryKind = "signal"
	// EntryEnd closes a journal. Value is the workflow's output, or Error is
	// its failure. A resume of an ended journal returns this outcome.
	EntryEnd EntryKind = "end"
)

// Entry is one record in a workflow's journal. A journal is append-only, and
// an entry's Seq is its position in it, counted from 0.
type Entry struct {
	Seq     int             `json:"seq"`
	Kind    EntryKind       `json:"kind"`
	Name    string          `json:"name"`
	Version string          `json:"version,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	Error   string          `json:"error,omitempty"`
	Time    time.Time       `json:"time"`
}

// JournalStore keeps workflow journals. It follows the storage-seam
// convention in docs/DESIGN.md: application state such as Found or Conflict
// is on the response, and error is reserved for storage failures.
//
// The journal is separate from the RunStore on purpose. A workflow writes a
// few entries, one per step or signal, and each must be stored before the
// step returns. A run's event log holds every text delta and is flushed once
// per turn. A workflow can also start several runs, one per parallel agent.
type JournalStore interface {
	// Append adds entries to the end of a journal, if the journal holds
	// exactly After entries. Otherwise nothing is written and the response
	// has Conflict set. Two engines that resume one workflow both read n
	// entries, and only the first Append at n succeeds. Appending at 0 to an
	// unknown ID creates the journal. The entries' Seq fields must run from
	// After upward; the store does not renumber them.
	Append(ctx context.Context, req AppendRequest) (AppendResponse, error)

	// Load returns a journal's entries in order. An unknown ID is
	// Found=false, not an error.
	Load(ctx context.Context, req LoadRequest) (LoadResponse, error)
}

// AppendRequest adds Entries to the journal ID, which must hold exactly After
// entries.
type AppendRequest struct {
	ID      string
	After   int
	Entries []Entry
}

// AppendResponse reports a lost race. Conflict means the journal did not hold
// After entries, and nothing was written.
type AppendResponse struct {
	Conflict bool
}

// LoadRequest fetches the journal ID.
type LoadRequest struct {
	ID string
}

// LoadResponse holds a journal's entries, oldest first.
type LoadResponse struct {
	Found   bool
	Entries []Entry
}

// MemoryJournal is a JournalStore in a map, safe for concurrent use. Nothing
// survives the process. Two engines sharing one MemoryJournal behave like two
// processes sharing a durable store, which is how the restart tests use it.
type MemoryJournal struct {
	mu       sync.Mutex
	journals map[string][]Entry
}

// NewMemoryJournal returns an empty MemoryJournal.
func NewMemoryJournal() *MemoryJournal {
	return &MemoryJournal{journals: map[string][]Entry{}}
}

// Append implements JournalStore.
func (m *MemoryJournal) Append(_ context.Context, req AppendRequest) (AppendResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.journals[req.ID]) != req.After {
		return AppendResponse{Conflict: true}, nil
	}
	for i, e := range req.Entries {
		if e.Seq != req.After+i {
			return AppendResponse{}, errBadSeq(req.ID, req.After+i, e.Seq)
		}
	}
	m.journals[req.ID] = append(m.journals[req.ID], cloneEntries(req.Entries)...)
	return AppendResponse{}, nil
}

// Load implements JournalStore. The entries are copies, so a caller may keep
// or change them.
func (m *MemoryJournal) Load(_ context.Context, req LoadRequest) (LoadResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.journals[req.ID]
	if !ok {
		return LoadResponse{}, nil
	}
	return LoadResponse{Found: true, Entries: cloneEntries(j)}, nil
}

func cloneEntries(es []Entry) []Entry {
	out := make([]Entry, len(es))
	for i, e := range es {
		e.Value = append(json.RawMessage(nil), e.Value...)
		if len(e.Value) == 0 {
			e.Value = nil
		}
		out[i] = e
	}
	return out
}
