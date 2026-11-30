package common

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// twoSonnets is a profile with two connections on one model id, one with a
// higher effort, plus a cheaper model.
func twoSonnets(t *testing.T) string {
	t.Helper()
	t.Setenv("TEST_ANTHROPIC_KEY", "test-key")
	path := filepath.Join(t.TempDir(), "profile.json")
	profile := `{"connections": {"connections": {
		"haiku": {"type": "anthropic", "model": "claude-haiku-5-5", "apiKeyEnv": "TEST_ANTHROPIC_KEY", "maxTokens": 1000, "price": {"input": 1, "output": 5}},
		"sonnet": {"type": "anthropic", "model": "claude-sonnet-5-5", "apiKeyEnv": "TEST_ANTHROPIC_KEY", "maxTokens": 1000, "price": {"input": 3, "output": 15}},
		"sonnet-high": {"type": "anthropic", "model": "claude-sonnet-5-5", "reasoningEffort": "high", "apiKeyEnv": "TEST_ANTHROPIC_KEY", "maxTokens": 1000, "price": {"input": 4, "output": 20}}
	}}}`
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// MODELS lists connections cheapest first. The first runs every step, and
// the rest are its escalations in order. Each entry is a connection, so two
// entries on one model id at different efforts stay apart, by name and by
// price (#410).
func TestModelsListsABaseAndItsEscalations(t *testing.T) {
	m, err := Models(twoSonnets(t), "haiku, sonnet,sonnet-high")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "haiku" || len(m.Escalations) != 2 || m.Escalations[0].Name != "sonnet" || m.Escalations[1].Name != "sonnet-high" {
		t.Fatalf("Models = %s then %v, want haiku then sonnet, sonnet-high", m.Name, m.Escalations)
	}
	if got := m.Label(); got != "haiku (claude-haiku-5-5, effort default)" {
		t.Errorf("Label = %q", got)
	}
	if got := m.Escalations[1].Label(); got != "sonnet-high (claude-sonnet-5-5, effort high)" {
		t.Errorf("Label = %q", got)
	}
	if _, err := Models(twoSonnets(t), "haiku,,sonnet"); err == nil {
		t.Error("an empty entry should be an error")
	}
}

// The ladder reads the escalations in order, and the run prices each one
// under its own name, so two entries sharing a model id never merge.
func TestClimbPricesEachEscalationByItsName(t *testing.T) {
	m, err := Models(twoSonnets(t), "haiku,sonnet,sonnet-high")
	if err != nil {
		t.Fatal(err)
	}
	m.Provider = agent.NewStubProvider()
	var got []Model
	var prices eval.Prices
	a := Agent{Name: "probe", Ladder: func(ctx context.Context) (eval.Ladder, func(), error) {
		got = EscalationsOf(ctx)
		mm, _ := ModelOf(ctx)
		prices = mm.Prices
		return eval.Ladder{}, func() {}, nil
	}}
	if _, err := Climb(context.Background(), a, m, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "sonnet" || got[1].Name != "sonnet-high" {
		t.Fatalf("EscalationsOf = %v, want sonnet then sonnet-high", got)
	}
	if prices["sonnet"].Input != 3 || prices["sonnet-high"].Input != 4 || prices["haiku"].Input != 1 {
		t.Errorf("prices = %v, want each entry's own", prices)
	}
}

// A scripted run of an agent with a scripted frontier gets it as its one
// escalation, and a run without escalations reads none.
func TestScriptedRunsGetTheScriptedFrontier(t *testing.T) {
	var got []Model
	a := Agent{Name: "probe", ScriptedFrontier: func() agent.Provider { return agent.NewStubProvider() }, Ladder: func(ctx context.Context) (eval.Ladder, func(), error) {
		got = EscalationsOf(ctx)
		return eval.Ladder{}, func() {}, nil
	}}
	if _, err := Climb(context.Background(), a, Model{Provider: agent.NewStubProvider(), Name: "scripted"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "scripted-frontier" {
		t.Errorf("EscalationsOf = %v, want the scripted frontier", got)
	}
	a.ScriptedFrontier = nil
	if _, err := Climb(context.Background(), a, Model{Provider: agent.NewStubProvider(), Name: "scripted"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("EscalationsOf = %v, want none", got)
	}
}
