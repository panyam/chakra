package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"

	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// TestCurrentRunIDLockFree is the deadlock regression for issue 1140. The
// session-scoped memory namespace func runs inside a turn while turnMu is
// already held. So currentRunID MUST read the run id without taking turnMu,
// because RunID would self-deadlock there.
func TestCurrentRunIDLockFree(t *testing.T) {
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	var out strings.Builder
	app, err := NewApp(testConfig(ts.URL), &out, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.AttachRun(context.Background(), "r1"); err != nil {
		t.Fatal(err)
	}

	app.turnMu.Lock()
	defer app.turnMu.Unlock()
	done := make(chan string, 1)
	go func() { done <- app.session.currentRunID() }()
	select {
	case got := <-done:
		if got != "r1" {
			t.Fatalf("currentRunID = %q, want r1", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("currentRunID blocked while turnMu was held — it must not take turnMu (1140 deadlock)")
	}
}

// TestSessionScopedMemoryIsolatesByRun proves that with SessionScoped on, a
// note remembered under one run id is invisible to another run. The store
// partitions by run-id namespace, and recall never crosses sessions.
func TestSessionScopedMemoryIsolatesByRun(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(
		// run r1: remember lang=Go
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: memory.RememberToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"key":"lang","value":"Go"}`)),
		}}},
		chakratest.StubTurn{Text: "saved"},
		// run r2: recall lang — should find nothing
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c2", Name: memory.RecallToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"query":"lang"}`)),
		}}},
		chakratest.StubTurn{Text: "nothing stored"},
	)
	memStore := store.NewInMemoryMemoryStore()
	cfg := testConfig(ts.URL)
	cfg.Memory = &MemoryConfig{SessionScoped: true}
	var out strings.Builder
	app, err := NewApp(cfg, &out, strings.NewReader(""),
		WithProvider(stub), WithMemoryStore(memStore), WithRunStore(store.NewInMemoryRunStore()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ctx := context.Background()

	if err := app.AttachRun(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "remember my language is Go"); err != nil {
		t.Fatal(err)
	}
	if err := app.AttachRun(ctx, "r2"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "what is my language?"); err != nil {
		t.Fatal(err)
	}

	// The store partitions by run id: r1 holds the note, r2 is empty.
	r1, _ := memStore.ListMemories(ctx, agent.ListMemoriesRequest{Namespace: "r1"})
	if len(r1.Items) != 1 || r1.Items[0].Item.Value != "Go" {
		t.Fatalf("r1 namespace = %+v, want lang=Go", r1.Items)
	}
	r2, _ := memStore.ListMemories(ctx, agent.ListMemoriesRequest{Namespace: "r2"})
	if len(r2.Items) != 0 {
		t.Fatalf("r2 namespace should be empty (isolation), got %+v", r2.Items)
	}

	// And recall on r2 fed the model nothing containing the r1 value.
	fed := toolMsgByID(t, stub.Requests()[3].Messages, "c2").Text
	if strings.Contains(fed, "Go") {
		t.Fatalf("recall on r2 leaked r1's note: %q", fed)
	}
}

// TestSessionScopedOffSharesScratchpad guards the opt-in default. With
// SessionScoped off, notes go to the shared default namespace whatever the
// active run is, so switching sessions does not isolate memory.
func TestSessionScopedOffSharesScratchpad(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: memory.RememberToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"key":"lang","value":"Go"}`)),
		}}},
		chakratest.StubTurn{Text: "saved"},
	)
	memStore := store.NewInMemoryMemoryStore()
	cfg := testConfig(ts.URL)
	cfg.Memory = &MemoryConfig{} // SessionScoped defaults false
	var out strings.Builder
	app, err := NewApp(cfg, &out, strings.NewReader(""),
		WithProvider(stub), WithMemoryStore(memStore), WithRunStore(store.NewInMemoryRunStore()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ctx := context.Background()

	if err := app.AttachRun(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "remember my language is Go"); err != nil {
		t.Fatal(err)
	}

	// The note is in the shared default namespace, not partitioned by run id.
	def, _ := memStore.ListMemories(ctx, agent.ListMemoriesRequest{Namespace: ""})
	if len(def.Items) != 1 || def.Items[0].Item.Value != "Go" {
		t.Fatalf("default namespace = %+v, want lang=Go (unscoped)", def.Items)
	}
	r1, _ := memStore.ListMemories(ctx, agent.ListMemoriesRequest{Namespace: "r1"})
	if len(r1.Items) != 0 {
		t.Fatalf("run-id namespace should be empty when SessionScoped is off, got %+v", r1.Items)
	}
}
