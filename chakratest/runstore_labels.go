package chakratest

import (
	"context"
	"maps"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
)

// CheckRunStoreLabels runs the RunStore contract for labels and UpdatedAt
// against s, which must be empty. Every backend's tests call it, so the
// memory, gorm and redis stores are held to one rule.
func CheckRunStoreLabels(t *testing.T, s agent.RunStore) {
	t.Helper()
	ctx := context.Background()

	created, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: "labelled", Labels: map[string]string{"owner": "u1", "title": "", "x": "1"}})
	if err != nil || !created.Created {
		t.Fatalf("CreateRun = %+v, %v", created, err)
	}
	wantLabels(t, s, "labelled", map[string]string{"owner": "u1", "x": "1"})

	again, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: "labelled", Labels: map[string]string{"owner": "u2"}})
	if err != nil || again.Created {
		t.Fatalf("second CreateRun = %+v, %v", again, err)
	}
	wantLabels(t, s, "labelled", map[string]string{"owner": "u1", "x": "1"})

	set, err := s.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "labelled", Labels: map[string]string{"title": "Trip", "x": ""}})
	if err != nil || !set.Found {
		t.Fatalf("SetRunLabels = %+v, %v", set, err)
	}
	wantLabels(t, s, "labelled", map[string]string{"owner": "u1", "title": "Trip"})

	missing, err := s.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "nope", Labels: map[string]string{"a": "b"}})
	if err != nil || missing.Found {
		t.Fatalf("SetRunLabels on an unknown run = %+v, %v", missing, err)
	}

	info := listed(t, s, "labelled")
	if !maps.Equal(info.Labels, map[string]string{"owner": "u1", "title": "Trip"}) {
		t.Fatalf("ListRuns labels = %v", info.Labels)
	}
	if info.UpdatedAt.Before(info.CreatedAt) || info.UpdatedAt.IsZero() {
		t.Fatalf("a run with no messages: UpdatedAt %v, CreatedAt %v", info.UpdatedAt, info.CreatedAt)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "labelled", Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
		t.Fatal(err)
	}
	if after := listed(t, s, "labelled"); !after.UpdatedAt.After(info.UpdatedAt) {
		t.Fatalf("UpdatedAt did not move on append: %v then %v", info.UpdatedAt, after.UpdatedAt)
	}

	fork, err := s.ForkRun(ctx, agent.ForkRunRequest{RunID: "labelled", NewRunID: "forked"})
	if err != nil || !fork.Created {
		t.Fatalf("ForkRun = %+v, %v", fork, err)
	}
	wantLabels(t, s, "forked", map[string]string{"owner": "u1", "title": "Trip"})
	if _, err := s.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "forked", Labels: map[string]string{"title": "Fork"}}); err != nil {
		t.Fatal(err)
	}
	wantLabels(t, s, "labelled", map[string]string{"owner": "u1", "title": "Trip"})
}

func wantLabels(t *testing.T, s agent.RunStore, id string, want map[string]string) {
	t.Helper()
	resp, err := s.LoadRun(context.Background(), agent.LoadRunRequest{RunID: id})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun(%q) = found %v, %v", id, resp.Found, err)
	}
	if !maps.Equal(resp.Run.Labels, want) {
		t.Fatalf("LoadRun(%q) labels = %v, want %v", id, resp.Run.Labels, want)
	}
}

func listed(t *testing.T, s agent.RunStore, id string) agent.RunInfo {
	t.Helper()
	cursor := ""
	for {
		resp, err := s.ListRuns(context.Background(), agent.ListRunsRequest{Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resp.Runs {
			if r.ID == id {
				return r
			}
		}
		if resp.NextCursor == "" {
			t.Fatalf("ListRuns has no run %q", id)
		}
		cursor = resp.NextCursor
	}
}
