package store

import (
	"context"
	"fmt"
	"testing"

	agent "github.com/panyam/chakra"
)

func TestScopedRunStore_HidesOtherScopes(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	alice := Scoped(inner, map[string]string{"owner": "alice"})
	bob := Scoped(inner, map[string]string{"owner": "bob"})

	mustCreate(t, alice, "a1")
	mustCreate(t, bob, "b1")
	msg := []agent.Message{{Role: agent.RoleUser, Text: "secret"}}
	if r, err := alice.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "a1", Messages: msg}); err != nil || !r.Found {
		t.Fatalf("alice appends to her run = %+v, %v", r, err)
	}

	if r, err := bob.LoadRun(ctx, agent.LoadRunRequest{RunID: "a1"}); err != nil || r.Found {
		t.Fatalf("bob loads alice's run = found %v, %v", r.Found, err)
	}
	if r, err := bob.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "a1", Messages: msg}); err != nil || r.Found {
		t.Fatalf("bob appends to alice's run = %+v, %v", r, err)
	}
	if r, err := bob.AppendEvents(ctx, agent.AppendEventsRequest{RunID: "a1"}); err != nil || r.Found {
		t.Fatalf("bob appends events to alice's run = %+v, %v", r, err)
	}
	if r, err := bob.ForkRun(ctx, agent.ForkRunRequest{RunID: "a1"}); err != nil || r.Found {
		t.Fatalf("bob forks alice's run = %+v, %v", r, err)
	}
	if r, err := bob.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "a1", Labels: map[string]string{"title": "x"}}); err != nil || r.Found {
		t.Fatalf("bob labels alice's run = %+v, %v", r, err)
	}
	if r, err := bob.CreateRun(ctx, agent.CreateRunRequest{RunID: "a1"}); err != nil || r.Created {
		t.Fatalf("bob claims alice's id = %+v, %v", r, err)
	}
	if run := mustLoad(t, inner, "a1"); len(run.Messages) != 1 || run.Labels["owner"] != "alice" {
		t.Fatalf("alice's run after bob's attempts = %d messages, labels %v", len(run.Messages), run.Labels)
	}

	list, err := bob.ListRuns(ctx, agent.ListRunsRequest{})
	if err != nil || len(list.Runs) != 1 || list.Runs[0].ID != "b1" {
		t.Fatalf("bob lists = %+v, %v", list.Runs, err)
	}
}

func TestScopedRunStore_StampsAndKeepsTheScope(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	alice := Scoped(inner, map[string]string{"owner": "alice"})

	created, err := alice.CreateRun(ctx, agent.CreateRunRequest{Labels: map[string]string{"owner": "bob", "title": "t"}})
	if err != nil || !created.Created {
		t.Fatalf("CreateRun = %+v, %v", created, err)
	}
	if run := mustLoad(t, inner, created.RunID); run.Labels["owner"] != "alice" || run.Labels["title"] != "t" {
		t.Fatalf("labels = %v, want the scope to win and title kept", run.Labels)
	}

	if _, err := alice.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: created.RunID, Labels: map[string]string{"owner": "", "title": "u"}}); err != nil {
		t.Fatal(err)
	}
	if run := mustLoad(t, inner, created.RunID); run.Labels["owner"] != "alice" || run.Labels["title"] != "u" {
		t.Fatalf("labels after set = %v, want owner kept", run.Labels)
	}

	fork, err := alice.ForkRun(ctx, agent.ForkRunRequest{RunID: created.RunID})
	if err != nil || !fork.Created {
		t.Fatalf("ForkRun = %+v, %v", fork, err)
	}
	if r, err := alice.LoadRun(ctx, agent.LoadRunRequest{RunID: fork.RunID}); err != nil || !r.Found {
		t.Fatalf("the fork is outside alice's view: %v", err)
	}
}

// Runs out of scope must not make a page come back short while more runs in
// scope remain, nor make it longer than Limit.
func TestScopedRunStore_ListRunsFillsPages(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	alice := Scoped(inner, map[string]string{"owner": "alice"})
	bob := Scoped(inner, map[string]string{"owner": "bob"})
	for i := range 6 {
		mustCreate(t, alice, fmt.Sprintf("a%d", i))
		mustCreate(t, bob, fmt.Sprintf("b%d", i))
		mustCreate(t, bob, fmt.Sprintf("c%d", i))
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		page, err := alice.ListRuns(ctx, agent.ListRunsRequest{Limit: 4, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Runs) > 4 {
			t.Fatalf("page of %d runs, limit 4", len(page.Runs))
		}
		if page.NextCursor != "" && len(page.Runs) < 4 {
			t.Fatalf("short page of %d with more to come", len(page.Runs))
		}
		for _, r := range page.Runs {
			seen[r.ID] = true
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
		if pages > 10 {
			t.Fatal("paging never ended")
		}
	}
	if len(seen) != 6 {
		t.Fatalf("alice saw %d runs, want 6: %v", len(seen), seen)
	}
}

func TestScoped_EmptyScopeIsInner(t *testing.T) {
	inner := NewInMemoryRunStore()
	if Scoped(inner, nil) != agent.RunStore(inner) {
		t.Fatal("an empty scope should return the inner store")
	}
}
