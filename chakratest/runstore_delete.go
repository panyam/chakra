package chakratest

import (
	"context"
	"testing"

	agent "github.com/panyam/chakra"
)

// CheckRunDeleter runs the RunDeleter contract against s, which must be
// empty. Every backend's tests call it, so the memory, gorm and redis stores
// are held to one rule (#544).
//
// It deletes a run with messages, events and labels, and checks that
// LoadRun, ListRuns and SetRunLabels no longer find it. A second delete, and
// a delete of an unknown run, are Found=false. A fork of the deleted run
// keeps its messages, and a sibling run is untouched.
func CheckRunDeleter(t *testing.T, s agent.RunStore) {
	t.Helper()
	ctx := context.Background()
	d, ok := s.(agent.RunDeleter)
	if !ok {
		t.Fatalf("%T does not implement agent.RunDeleter", s)
	}

	for _, id := range []string{"doomed", "sibling"} {
		if r, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: id, Labels: map[string]string{"owner": "u1"}}); err != nil || !r.Created {
			t.Fatalf("CreateRun(%s) = %+v, %v", id, r, err)
		}
		if _, err := s.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: id, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi " + id}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendEvents(ctx, agent.AppendEventsRequest{RunID: id, Events: []agent.Event{{Kind: agent.EventTurnBegin}}}); err != nil {
			t.Fatal(err)
		}
	}
	fork, err := s.ForkRun(ctx, agent.ForkRunRequest{RunID: "doomed", NewRunID: "fork"})
	if err != nil || !fork.Created {
		t.Fatalf("ForkRun = %+v, %v", fork, err)
	}

	del, err := d.DeleteRun(ctx, agent.DeleteRunRequest{RunID: "doomed"})
	if err != nil || !del.Found {
		t.Fatalf("DeleteRun = %+v, %v", del, err)
	}
	if got, err := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "doomed"}); err != nil || got.Found {
		t.Fatalf("LoadRun after delete = found %v, %v", got.Found, err)
	}
	if set, err := s.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "doomed", Labels: map[string]string{"title": "x"}}); err != nil || set.Found {
		t.Fatalf("SetRunLabels after delete = %+v, %v", set, err)
	}
	if ids := listedIDs(t, s); ids["doomed"] || !ids["sibling"] || !ids["fork"] {
		t.Fatalf("ListRuns after delete = %v, want sibling and fork only", ids)
	}
	for _, id := range []string{"sibling", "fork"} {
		got, err := s.LoadRun(ctx, agent.LoadRunRequest{RunID: id})
		if err != nil || !got.Found || len(got.Run.Messages) != 1 {
			t.Fatalf("LoadRun(%s) after deleting another run = %+v, %v", id, got, err)
		}
	}
	if sib, _ := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "sibling"}); len(sib.Run.Events) != 1 || sib.Run.Labels["owner"] != "u1" {
		t.Fatalf("the sibling lost its events or labels: %+v", sib.Run)
	}

	for _, id := range []string{"doomed", "never"} {
		if again, err := d.DeleteRun(ctx, agent.DeleteRunRequest{RunID: id}); err != nil || again.Found {
			t.Fatalf("DeleteRun(%s) of a missing run = %+v, %v", id, again, err)
		}
	}

	// The id is free again, and a new run under it starts empty.
	if r, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: "doomed"}); err != nil || !r.Created {
		t.Fatalf("CreateRun reusing a deleted id = %+v, %v", r, err)
	}
	if got, _ := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "doomed"}); len(got.Run.Messages) != 0 || len(got.Run.Events) != 0 || len(got.Run.Labels) != 0 {
		t.Fatalf("a run reusing a deleted id kept old data: %+v", got.Run)
	}
}

func listedIDs(t *testing.T, s agent.RunStore) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	cursor := ""
	for {
		resp, err := s.ListRuns(context.Background(), agent.ListRunsRequest{Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resp.Runs {
			ids[r.ID] = true
		}
		if resp.NextCursor == "" {
			return ids
		}
		cursor = resp.NextCursor
	}
}
