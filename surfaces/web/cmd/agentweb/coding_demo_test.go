package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	web "github.com/panyam/chakra/surfaces/web"
	"github.com/panyam/mcpkit/core"
)

func toolsNamed(names ...string) []core.ToolDef {
	out := make([]core.ToolDef, len(names))
	for i, n := range names {
		out[i] = core.ToolDef{Name: n}
	}
	return out
}

// playScript feeds the provider's own calls back with the given results
// until it answers, and returns the tools it called and its answer.
func playScript(t *testing.T, tools []core.ToolDef, history []agent.Message, result func(name string) string) ([]string, string) {
	t.Helper()
	msgs := append(history, agent.Message{Role: agent.RoleUser, Text: "fix the tests"})
	var called []string
	for i := 0; i < 20; i++ {
		resp := codingDemoProvider{}.next(agent.ProviderRequest{Messages: msgs, Tools: tools})
		if len(resp.ToolCalls) == 0 {
			return called, resp.Text
		}
		c := resp.ToolCalls[0]
		called = append(called, c.Name)
		msgs = append(msgs,
			agent.Message{Role: agent.RoleAssistant, ToolCalls: resp.ToolCalls},
			agent.Message{Role: agent.RoleTool, ToolCallID: c.ID, Text: result(c.Name)})
	}
	t.Fatalf("no answer after 20 steps; called %v", called)
	return nil, ""
}

func TestCodingDemoScript(t *testing.T) {
	buggy, _ := os.ReadFile(filepath.Join(fixtureDir(t), "stats", "stats.go"))
	fixed := strings.Replace(string(buggy), demoBuggyLoop, "for i := 0; i < len(xs); i++ {", 1)
	all := toolsNamed("update_plan", "read_file", "shell", "apply_patch")
	for _, c := range []struct {
		name   string
		tools  []core.ToolDef
		read   string
		called string
		answer string
	}{
		{"buggy fixture", all, string(buggy), "update_plan read_file shell apply_patch shell update_plan", "Fixed Sum's loop"},
		{"already fixed", all, fixed, "update_plan read_file shell", "nothing to fix"},
		{"another repo", all, "no such file", "update_plan read_file shell", "only know"},
		{"no shell offered", toolsNamed("read_file", "apply_patch"), string(buggy), "read_file apply_patch", "Fixed Sum's loop"},
		{"no read offered", toolsNamed("shell"), "", "shell", "no read_file tool"},
	} {
		t.Run(c.name, func(t *testing.T) {
			called, answer := playScript(t, c.tools, nil, func(name string) string {
				if name == "read_file" {
					return c.read
				}
				return "ok"
			})
			if got := strings.Join(called, " "); got != c.called {
				t.Errorf("called %q, want %q", got, c.called)
			}
			if !strings.Contains(answer, c.answer) {
				t.Errorf("answer %q, want it to contain %q", answer, c.answer)
			}
		})
	}
}

// A second turn plays the script again rather than reading the first
// turn's results as its own.
func TestCodingDemoScriptRestartsEachTurn(t *testing.T) {
	tools := toolsNamed("read_file")
	first := []agent.Message{
		{Role: agent.RoleUser, Text: "first"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "demo-1-read", Name: "read_file"}}},
		{Role: agent.RoleTool, ToolCallID: "demo-1-read", Text: "func Sum"},
		{Role: agent.RoleAssistant, Text: "done"},
	}
	called, _ := playScript(t, tools, first, func(string) string { return "func Sum" })
	if strings.Join(called, " ") != "read_file" {
		t.Errorf("second turn called %v, want one read_file", called)
	}
}

func fixtureDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../../../../examples/coding-harness/testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// With --coding-demo, a /code/ session fixes the fixture without building
// the config's connection. The config's only connection points at a local
// server that isn't running, so a turn on it would fail.
func TestCodingDemoSessionFixesTheFixture(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"approval": {"mode": "allow"}, "connections": {"active": "local", "connections": {"local": {"type": "lmstudio", "model": "qwen", "baseUrl": "http://127.0.0.1:1/v1"}}}}`
	ws := `{"editTools": ["apply_patch"], "plan": true}`
	for name, body := range map[string]string{"config.json": cfg, "workspace.json": ws} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prof, err := codingProduct(codingOptions{dir: dir, fixture: fixtureDir(t), stateDir: t.TempDir(), demo: true})
	if err != nil {
		t.Fatal(err)
	}
	app, err := prof.Build(context.Background(), web.SessionSpec{ID: "coding-demo"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(context.Background(), "make the tests pass"); err != nil {
		t.Fatal(err)
	}
	root := strings.TrimPrefix(app.Roots()[0].URI, "file://")
	got, err := os.ReadFile(filepath.Join(root, "stats", "stats.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "for i := 0; i < len(xs); i++ {") {
		t.Errorf("stats.go after the turn:\n%s", got)
	}
}
