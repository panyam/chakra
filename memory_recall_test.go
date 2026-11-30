package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func putAll(t *testing.T, s MemoryStore, items ...MemoryItem) {
	t.Helper()
	for _, it := range items {
		if _, err := s.PutMemory(context.Background(), PutMemoryRequest{Item: it}); err != nil {
			t.Fatal(err)
		}
	}
}

// RecallRelevant with ByDate lists the notes oldest first by CreatedAt, so a
// newer note comes after the one it replaces, and Heading replaces the
// default first line (#408).
func TestRecallRelevantByDateWithAHeading(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2023, 5, d, 0, 0, 0, 0, time.UTC) }
	s := NewInMemoryMemoryStore()
	putAll(t, s,
		MemoryItem{Key: "b-new", Value: "class on Friday", CreatedAt: day(20)},
		MemoryItem{Key: "a-old", Value: "class on Thursday", CreatedAt: day(2)},
	)
	src, err := NewMemorySource(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := src.RecallRelevant(context.Background(), "class", RecallOptions{ByDate: true, Heading: "Oldest first:"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Oldest first:\n- a-old: class on Thursday\n- b-new: class on Friday"; got != want {
		t.Errorf("RecallRelevant = %q, want %q", got, want)
	}
}

// recall's limit caps how many notes it lists, and says how many it left
// out, so an empty query can't fill a small window (#408).
func TestRecallToolLimit(t *testing.T) {
	s := NewInMemoryMemoryStore()
	for i := range 30 {
		putAll(t, s, MemoryItem{Key: fmt.Sprintf("k%02d", i), Value: "v"})
	}
	src, err := NewMemorySource(s, WithRecallLimit(10))
	if err != nil {
		t.Fatal(err)
	}
	call := func(args map[string]any) string {
		t.Helper()
		r, err := src.Call(context.Background(), RecallToolName, args)
		if err != nil || r.IsError {
			t.Fatalf("recall %v: %v %+v", args, err, r)
		}
		return toolResultText(r)
	}
	if out := call(map[string]any{}); strings.Count(out, "\n- ") != 9 || !strings.Contains(out, "20 more") {
		t.Errorf("recall with no query = %q, want 10 notes and a line saying 20 more", out)
	}
	if out := call(map[string]any{"limit": 3}); strings.Count(out, "- k") != 3 || !strings.Contains(out, "27 more") {
		t.Errorf("recall limit 3 = %q, want 3 notes and 27 more", out)
	}
	if out := call(map[string]any{"limit": 100}); strings.Count(out, "- k") != 30 || strings.Contains(out, "more") {
		t.Errorf("recall limit 100 = %q, want all 30 notes", out)
	}
}

// Without WithRecallLimit, recall lists up to 50 notes.
func TestRecallToolDefaultLimit(t *testing.T) {
	s := NewInMemoryMemoryStore()
	for i := range 60 {
		putAll(t, s, MemoryItem{Key: fmt.Sprintf("k%02d", i), Value: "v"})
	}
	src, err := NewMemorySource(s)
	if err != nil {
		t.Fatal(err)
	}
	r, err := src.Call(context.Background(), RecallToolName, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if out := toolResultText(r); strings.Count(out, "- k") != 50 || !strings.Contains(out, "10 more") {
		t.Errorf("recall = %q, want 50 notes and 10 more", out)
	}
}
