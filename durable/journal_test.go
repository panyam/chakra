package durable

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

func entry(seq int, name string) Entry {
	return Entry{Seq: seq, Kind: EntryStep, Name: name, Value: json.RawMessage(`1`)}
}

func TestMemoryJournalUnknownIDIsNotFound(t *testing.T) {
	resp, err := NewMemoryJournal().Load(context.Background(), LoadRequest{ID: "nope"})
	if err != nil || resp.Found {
		t.Fatalf("Load(unknown) = %+v, %v; want Found=false, nil", resp, err)
	}
}

func TestMemoryJournalAppendsInOrder(t *testing.T) {
	ctx := context.Background()
	j := NewMemoryJournal()
	if r, err := j.Append(ctx, AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(0, "a"), entry(1, "b")}}); err != nil || r.Conflict {
		t.Fatalf("first append = %+v, %v", r, err)
	}
	if r, err := j.Append(ctx, AppendRequest{ID: "w", After: 2, Entries: []Entry{entry(2, "c")}}); err != nil || r.Conflict {
		t.Fatalf("second append = %+v, %v", r, err)
	}
	resp, err := j.Load(ctx, LoadRequest{ID: "w"})
	if err != nil || !resp.Found {
		t.Fatalf("Load = %+v, %v", resp, err)
	}
	var names []string
	for _, e := range resp.Entries {
		names = append(names, e.Name)
	}
	if got := len(names); got != 3 || names[0] != "a" || names[1] != "b" || names[2] != "c" {
		t.Fatalf("names = %v, want [a b c]", names)
	}
}

func TestMemoryJournalAppendAtWrongLengthConflicts(t *testing.T) {
	ctx := context.Background()
	j := NewMemoryJournal()
	j.Append(ctx, AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(0, "a")}})
	r, err := j.Append(ctx, AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(0, "x")}})
	if err != nil || !r.Conflict {
		t.Fatalf("stale append = %+v, %v; want Conflict", r, err)
	}
	resp, _ := j.Load(ctx, LoadRequest{ID: "w"})
	if len(resp.Entries) != 1 || resp.Entries[0].Name != "a" {
		t.Fatalf("a conflicting append wrote: %+v", resp.Entries)
	}
}

func TestMemoryJournalRejectsMisnumberedEntries(t *testing.T) {
	_, err := NewMemoryJournal().Append(context.Background(), AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(1, "a")}})
	if err == nil {
		t.Fatal("an entry with seq 1 at position 0 was accepted")
	}
}

// Two engines race to append at the same position, as two processes resuming
// one workflow would. Exactly one wins.
func TestMemoryJournalOneWinnerPerPosition(t *testing.T) {
	ctx := context.Background()
	j := NewMemoryJournal()
	var wg sync.WaitGroup
	wins := make(chan int, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := j.Append(ctx, AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(0, "x")}})
			if err == nil && !r.Conflict {
				wins <- i
			}
		}(i)
	}
	wg.Wait()
	close(wins)
	if n := len(wins); n != 1 {
		t.Fatalf("%d appends won position 0, want 1", n)
	}
}

func TestMemoryJournalLoadReturnsCopies(t *testing.T) {
	ctx := context.Background()
	j := NewMemoryJournal()
	j.Append(ctx, AppendRequest{ID: "w", After: 0, Entries: []Entry{entry(0, "a")}})
	first, _ := j.Load(ctx, LoadRequest{ID: "w"})
	first.Entries[0].Value[0] = '9'
	first.Entries[0].Name = "changed"
	again, _ := j.Load(ctx, LoadRequest{ID: "w"})
	if again.Entries[0].Name != "a" || string(again.Entries[0].Value) != "1" {
		t.Fatalf("changing a loaded entry changed the store: %+v", again.Entries[0])
	}
}
