package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"

	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// TestSubAgentCannotReachParentMemory enforces the issue 1151 decision. A
// sub-agent persona has no working memory and cannot touch the parent's
// scratchpad. The persona is built over serverTools only, so a remember call
// from inside it hits an unknown tool, and the parent's memory store is still
// empty. If a change ever hands personas the aggregate that has memory,
// remember succeeds and this fails.
func TestSubAgentCannotReachParentMemory(t *testing.T) {
	ts := startTestServer(t)

	// One StubProvider serves both agents (shared turn counter), in order:
	// main delegates -> worker tries to remember -> worker replies -> main answers.
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "d1", Name: "worker",
			Args: core.NewRawJSON(json.RawMessage(`{"task":"clean up the imports"}`)),
		}}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "m1", Name: memory.RememberToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"key":"ran","value":"cleaned imports"}`)),
		}}},
		chakratest.StubTurn{Text: "could not save"}, // worker's reply after the failed remember
		chakratest.StubTurn{Text: "done"},           // main synthesizes
	)

	cfg := testConfig(ts.URL)
	cfg.Memory = &MemoryConfig{}
	cfg.SubAgents = []SubAgentConfig{{
		Name: "worker", Description: "does cleanup", Instructions: "You clean up.",
	}}
	memStore := store.NewInMemoryMemoryStore()
	app, err := NewApp(cfg, nil, strings.NewReader(""), WithProvider(stub), WithMemoryStore(memStore))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if err := app.RunTurn(context.Background(), "clean up my code"); err != nil {
		t.Fatal(err)
	}

	// The worker actually ran (main delegated, worker took two turns, main
	// synthesized), so the guard below can't pass vacuously.
	if n := len(stub.Requests()); n != 4 {
		t.Fatalf("expected 4 model calls (main + worker×2 + main), got %d", n)
	}

	// The worker's remember hit an unknown tool. Its second request has the
	// tool result for m1, and it does not confirm a save.
	fed := toolMsgByID(t, stub.Requests()[2].Messages, "m1").Text
	if !strings.Contains(fed, "unknown tool") {
		t.Fatalf("sub-agent's remember should have been an unknown tool, got %q", fed)
	}

	// The invariant: the parent's memory store is untouched by the sub-agent.
	got, _ := memStore.ListMemories(context.Background(), agent.ListMemoriesRequest{})
	if len(got.Items) != 0 {
		t.Fatalf("sub-agent reached the parent's memory store (1151 violation): %+v", got.Items)
	}
}
