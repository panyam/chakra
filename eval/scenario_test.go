package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"

	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// TestRunScenarioThreadsMemoryAcrossTurns is the deterministic plumbing
// test for the multi-turn harness. The model remembers a fact on turn 1, then
// recalls it and answers on turn 2. That proves history and the shared
// MemorySource thread across turns without a live model.
func TestRunScenarioThreadsMemoryAcrossTurns(t *testing.T) {
	stub := chakratest.NewStubProvider(
		// scenario turn 1: remember
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: memory.RememberToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"key":"lang","value":"Go"}`)),
		}}},
		chakratest.StubTurn{Text: "saved"},
		// scenario turn 2: recall, then answer
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c2", Name: memory.RecallToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"query":"lang"}`)),
		}}},
		chakratest.StubTurn{Text: "your language is Go"},
	)

	results, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: stub},
		Scenario{Name: "recall", Turns: []string{"remember my language is Go", "what is my language?"}, Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d turn results, want 2", len(results))
	}

	// the graded (final) turn answers from recalled memory
	final := Final(results)
	if final.Turn == nil || !strings.Contains(final.Turn.Text, "Go") {
		t.Fatalf("final answer = %+v, want it to contain the recalled value", final.Turn)
	}

	// turn 2's first model call saw turn 1's history (threading)
	secondTurnReq := stub.Requests()[2]
	var sawRemember bool
	for _, m := range secondTurnReq.Messages {
		if m.Role == agent.RoleTool && strings.Contains(m.Text, "remembered") {
			sawRemember = true
		}
	}
	if !sawRemember {
		t.Fatal("second turn did not see the first turn's history; threading is broken")
	}
}

// TestRunScenarioUsesInjectedStore proves NewMemoryStore is honored, so the
// harness can grade a specific MemoryStore impl (redis, gorm, semantic)
// through the same scenarios rather than always the in-memory default.
func TestRunScenarioUsesInjectedStore(t *testing.T) {
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: memory.RememberToolName,
			Args: core.NewRawJSON(json.RawMessage(`{"key":"lang","value":"Go"}`)),
		}}},
		chakratest.StubTurn{Text: "saved"},
	)

	// keep a reference to a store and hand it to RunScenario via the factory,
	// assert the remember call wrote to THAT store, not a hidden default.
	injected := store.NewInMemoryMemoryStore()
	built := 0
	_, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: stub},
		Scenario{
			Name:           "injected",
			Turns:          []string{"remember my language is Go"},
			NewMemoryStore: func() (agent.MemoryStore, error) { built++; return injected, nil },
		})
	if err != nil {
		t.Fatal(err)
	}
	if built != 1 {
		t.Fatalf("factory built %d times, want exactly 1 per RunScenario", built)
	}
	got, _ := injected.ListMemories(context.Background(), agent.ListMemoriesRequest{})
	if len(got.Items) != 1 || got.Items[0].Item.Value != "Go" {
		t.Fatalf("injected store = %+v, want the scenario to have used it", got.Items)
	}
}

func TestRunScenarioMemoryStoreErrorIsHarnessError(t *testing.T) {
	_, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: chakratest.NewStubProvider()},
		Scenario{
			Name:           "bad-store",
			Turns:          []string{"hi"},
			NewMemoryStore: func() (agent.MemoryStore, error) { return nil, errFactory },
		})
	if err == nil {
		t.Fatal("a store-factory error should surface as a harness error")
	}
}

var errFactory = fmt.Errorf("boom")

func TestRunScenarioReportsHarnessError(t *testing.T) {
	// no Provider -> NewRunner rejects -> harness-level error, not a Result
	_, err := RunScenario(context.Background(), agent.RunnerConfig{},
		Scenario{Name: "bad", Turns: []string{"hi"}})
	if err == nil {
		t.Fatal("expected a harness error for a missing provider")
	}
}

func TestRunScenarioWithoutMemory(t *testing.T) {
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "one"},
		chakratest.StubTurn{Text: "two"},
	)
	results, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: stub},
		Scenario{Name: "plain", Turns: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || Final(results).Turn.Text != "two" {
		t.Fatalf("plain scenario = %+v", results)
	}
}
