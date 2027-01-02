package host

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// With ReadOnlyTools the model sees only tools that say they read, and a call
// to another one by name fails without running it.
func TestReadOnlyToolsHidesAndRefusesTheRest(t *testing.T) {
	type none struct{}
	wrote := false
	fs := agent.NewFuncSource()
	if err := agent.AddFunc(fs, "look", "reads", func(context.Context, none) (string, error) { return "seen", nil }, agent.ReadOnly()); err != nil {
		t.Fatal(err)
	}
	if err := agent.AddFunc(fs, "write", "writes", func(context.Context, none) (string, error) { wrote = true; return "done", nil }); err != nil {
		t.Fatal(err)
	}
	prov := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "a", Name: "write", Args: core.NewRawJSON([]byte(`{}`))}}},
		chakratest.StubTurn{Text: "ok", FinishReason: "stop"},
	)
	cfg := &Config{
		Model: ModelConfig{BaseURL: "http://stub", Model: "m"}, ReadOnlyTools: true,
		SubAgents: []SubAgentConfig{{Name: "helper", Description: "can write"}},
	}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(prov), WithToolSource("own", fs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "write it"); err != nil && !errors.Is(err, agent.ErrUnknownTool) {
		t.Fatal(err)
	}
	var names []string
	for _, d := range prov.Requests()[0].Tools {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "look") || slices.Contains(names, "write") || slices.Contains(names, "helper") {
		t.Errorf("offered %v, want look without write or helper", names)
	}
	if wrote {
		t.Error("the hidden tool ran")
	}
}
