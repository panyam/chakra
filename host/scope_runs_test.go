package host

import (
	"context"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

func TestScopeRunsKeepsUsersApart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	turn := chakratest.StubTurn{Text: "ok"}
	var out strings.Builder
	alice := newPersistedApp(t, st, chakratest.NewStubProvider(turn), &out)
	bob := newPersistedApp(t, st, chakratest.NewStubProvider(turn), &out)
	if err := alice.ScopeRuns(map[string]string{"owner": "alice"}); err != nil {
		t.Fatal(err)
	}
	if err := bob.ScopeRuns(map[string]string{"owner": "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := alice.RunTurn(ctx, "alice's secret"); err != nil {
		t.Fatal(err)
	}
	if err := bob.RunTurn(ctx, "hello"); err != nil {
		t.Fatal(err)
	}

	runs, err := bob.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != bob.RunID() {
		t.Fatalf("bob's /sessions lists %+v, want only his run %q", runs, bob.RunID())
	}
	if err := bob.Resume(ctx, alice.RunID()); err == nil {
		t.Fatal("bob resumed alice's run")
	}
	if err := bob.AttachRun(ctx, alice.RunID()); err == nil {
		t.Fatal("bob attached alice's run")
	}
}

func TestScopeRunsRefusedOnceARunIsAttached(t *testing.T) {
	var out strings.Builder
	app := newPersistedApp(t, store.NewInMemoryRunStore(), chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"}), &out)
	if err := app.RunTurn(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if err := app.ScopeRuns(map[string]string{"owner": "alice"}); err == nil {
		t.Fatal("ScopeRuns after a run was attached should fail")
	}
}
