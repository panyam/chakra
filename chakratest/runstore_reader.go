package chakratest

import (
	"context"
	"fmt"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
)

// CheckRunReader runs the RunReader contract against s, which must be empty.
// Every backend's tests call it, so all of them page by one rule (#717).
//
// It covers an empty run, a page that ends exactly at the end of the log, a
// start past the end, an append between two pages, a sibling run whose
// entries are written in between, and an unknown run. It compares the pages
// and the header with LoadRun and ListRuns.
func CheckRunReader(t *testing.T, s agent.RunStore) {
	t.Helper()
	ctx := context.Background()
	if _, ok := s.(agent.RunReader); !ok {
		t.Fatalf("%T does not implement agent.RunReader", s)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	add := func(id string, count int) {
		t.Helper()
		for range count {
			n++
			_, err := s.AppendEvents(ctx, agent.AppendEventsRequest{RunID: id, Events: []agent.Event{{Kind: agent.EventTextDelta, Text: fmt.Sprint(id, n)}}})
			must(err)
			_, err = s.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: id, Messages: []agent.Message{{Role: agent.RoleAssistant, Text: fmt.Sprint(id, n), Interrupted: true}}})
			must(err)
		}
	}
	// check reads both logs' page and compares it with the same cut of
	// LoadRun.
	check := func(what string, after, limit, wantLen int, wantMore bool) (next int) {
		t.Helper()
		whole, err := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "r"})
		must(err)
		ev, err := agent.ListRunEvents(ctx, s, agent.ListRunEventsRequest{RunID: "r", After: after, Limit: limit})
		must(err)
		ms, err := agent.ListRunMessages(ctx, s, agent.ListRunMessagesRequest{RunID: "r", After: after, Limit: limit})
		must(err)
		wantNext := max(after, 0) + wantLen
		if !ev.Found || len(ev.Events) != wantLen || ev.Next != wantNext || ev.More != wantMore {
			t.Fatalf("%s: events page = %d entries, next %d, more %v, found %v; want %d, %d, %v, true", what, len(ev.Events), ev.Next, ev.More, ev.Found, wantLen, wantNext, wantMore)
		}
		if !ms.Found || len(ms.Messages) != wantLen || ms.Next != wantNext || ms.More != wantMore {
			t.Fatalf("%s: messages page = %d entries, next %d, more %v, found %v; want %d, %d, %v, true", what, len(ms.Messages), ms.Next, ms.More, ms.Found, wantLen, wantNext, wantMore)
		}
		for i := range wantLen {
			at := max(after, 0) + i
			if got, want := ev.Events[i].Text, whole.Run.Events[at].Text; got != want {
				t.Errorf("%s: event %d = %q, want %q", what, at, got, want)
			}
			if got, want := ms.Messages[i].Text, whole.Run.Messages[at].Text; got != want {
				t.Errorf("%s: message %d = %q, want %q", what, at, got, want)
			}
			if !ms.Messages[i].Interrupted {
				t.Errorf("%s: message %d isn't interrupted any more", what, at)
			}
		}
		return ev.Next
	}

	for _, id := range []string{"r", "sibling"} {
		_, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: id, Labels: map[string]string{"owner": "u1"}})
		must(err)
	}
	check("empty run", 0, 2, 0, false)
	for range 4 {
		add("sibling", 1)
		add("r", 1)
	}
	next := check("first page", 0, 2, 2, true)
	check("exact end", next, 2, 2, false)
	check("the end", 4, 2, 0, false)
	check("past the end", 9, 2, 0, false)
	check("negative start", -3, 3, 3, true)
	check("default limit", 0, 0, 4, false)
	check("limit past the end", 1, 1<<40, 3, false)
	add("r", 1)
	check("after an append", next, 3, 3, false)

	info, err := agent.LoadRunInfo(ctx, s, agent.LoadRunInfoRequest{RunID: "r"})
	must(err)
	list, err := s.ListRuns(ctx, agent.ListRunsRequest{})
	must(err)
	for _, want := range list.Runs {
		if want.ID != "r" {
			continue
		}
		got := info.Info
		if !info.Found || got.ID != "r" || got.MessageCount != 5 || got.Labels["owner"] != "u1" || !got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
			t.Errorf("LoadRunInfo = %+v, found %v; ListRuns has %+v", got, info.Found, want)
		}
		if got.UpdatedAt.Before(got.CreatedAt.Add(-time.Second)) {
			t.Errorf("UpdatedAt %v is before CreatedAt %v", got.UpdatedAt, got.CreatedAt)
		}
	}
	fork, err := s.ForkRun(ctx, agent.ForkRunRequest{RunID: "r", NewRunID: "f", AtMessage: 2})
	must(err)
	if got, err := agent.LoadRunInfo(ctx, s, agent.LoadRunInfoRequest{RunID: fork.RunID}); err != nil || got.Info.ParentID != "r" || got.Info.ForkPoint != 2 || got.Info.MessageCount != 2 {
		t.Errorf("fork's LoadRunInfo = %+v, %v", got, err)
	}

	if got, err := agent.LoadRunInfo(ctx, s, agent.LoadRunInfoRequest{RunID: "nope"}); err != nil || got.Found {
		t.Errorf("unknown run's LoadRunInfo = %+v, %v", got, err)
	}
	if got, err := agent.ListRunEvents(ctx, s, agent.ListRunEventsRequest{RunID: "nope"}); err != nil || got.Found {
		t.Errorf("unknown run's ListRunEvents = %+v, %v", got, err)
	}
	if got, err := agent.ListRunMessages(ctx, s, agent.ListRunMessagesRequest{RunID: "nope"}); err != nil || got.Found {
		t.Errorf("unknown run's ListRunMessages = %+v, %v", got, err)
	}
}
