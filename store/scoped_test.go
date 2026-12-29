package store

import (
	"context"
	"errors"
	"fmt"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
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

// A scoped view deletes only its own runs. Another scope's run is
// Found=false and stays in the store, and a view over a store that can't
// delete says so.
func TestScopedRunStore_DeletesOnlyItsOwnRuns(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	mine := Scoped(inner, map[string]string{"owner": "u1"})
	theirs := Scoped(inner, map[string]string{"owner": "u2"})
	for _, c := range []struct {
		s  agent.RunStore
		id string
	}{{mine, "a"}, {theirs, "b"}} {
		if r, err := c.s.CreateRun(ctx, agent.CreateRunRequest{RunID: c.id}); err != nil || !r.Created {
			t.Fatalf("CreateRun(%s) = %+v, %v", c.id, r, err)
		}
	}
	del := mine.(agent.RunDeleter)
	if r, err := del.DeleteRun(ctx, agent.DeleteRunRequest{RunID: "b"}); err != nil || r.Found {
		t.Fatalf("deleting another scope's run = %+v, %v", r, err)
	}
	if r, _ := inner.LoadRun(ctx, agent.LoadRunRequest{RunID: "b"}); !r.Found {
		t.Fatal("another scope's run was deleted")
	}
	if r, err := del.DeleteRun(ctx, agent.DeleteRunRequest{RunID: "a"}); err != nil || !r.Found {
		t.Fatalf("deleting its own run = %+v, %v", r, err)
	}
	if r, _ := inner.LoadRun(ctx, agent.LoadRunRequest{RunID: "a"}); r.Found {
		t.Fatal("its own run survived the delete")
	}

	// u2 now claims the freed id. The u1 view must not vouch for it from
	// its cache.
	if r, err := theirs.CreateRun(ctx, agent.CreateRunRequest{RunID: "a"}); err != nil || !r.Created {
		t.Fatalf("reusing the id = %+v, %v", r, err)
	}
	if r, _ := mine.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: "a", Labels: map[string]string{"title": "x"}}); r.Found {
		t.Fatal("the u1 view still writes to a run u2 now holds")
	}

	plain := Scoped(noDelete{inner}, map[string]string{"owner": "u2"})
	if _, err := plain.(agent.RunDeleter).DeleteRun(ctx, agent.DeleteRunRequest{RunID: "b"}); !errors.Is(err, agent.ErrRunDeleteUnsupported) {
		t.Fatalf("a view over a store that can't delete returned %v", err)
	}
}

// noDelete hides the inner store's DeleteRun.
type noDelete struct{ agent.RunStore }

func TestScopedRunStoreReader(t *testing.T) {
	chakratest.CheckRunReader(t, Scoped(NewInMemoryRunStore(), map[string]string{"owner": "u1"}))
}

// loadOnly hides a store's optional interfaces.
type loadOnly struct{ agent.RunStore }

// A store written before RunReader pages through LoadRun.
func TestScopedRunStoreReaderOverAStoreWithoutOne(t *testing.T) {
	chakratest.CheckRunReader(t, Scoped(loadOnly{NewInMemoryRunStore()}, map[string]string{"owner": "u1"}))
}

func TestScopedRunStoreReaderHidesOtherScopes(t *testing.T) {
	ctx := context.Background()
	inner := NewInMemoryRunStore()
	if _, err := inner.CreateRun(ctx, agent.CreateRunRequest{RunID: "theirs", Labels: map[string]string{"owner": "u2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := inner.AppendEvents(ctx, agent.AppendEventsRequest{RunID: "theirs", Events: []agent.Event{{Kind: agent.EventTurnBegin}}}); err != nil {
		t.Fatal(err)
	}
	mine := Scoped(inner, map[string]string{"owner": "u1"})
	if r, err := agent.LoadRunInfo(ctx, mine, agent.LoadRunInfoRequest{RunID: "theirs"}); err != nil || r.Found || r.Info.ID != "" {
		t.Errorf("LoadRunInfo = %+v, %v", r, err)
	}
	if r, err := agent.ListRunEvents(ctx, mine, agent.ListRunEventsRequest{RunID: "theirs"}); err != nil || r.Found || len(r.Events) != 0 {
		t.Errorf("ListRunEvents = %+v, %v", r, err)
	}
	if r, err := agent.ListRunMessages(ctx, mine, agent.ListRunMessagesRequest{RunID: "theirs"}); err != nil || r.Found {
		t.Errorf("ListRunMessages = %+v, %v", r, err)
	}
}
