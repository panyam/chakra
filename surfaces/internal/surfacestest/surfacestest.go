// Package surfacestest checks that every surface builds the same App from the
// same config. agentchat, agentweb and the coding agent each have a test that
// builds Fixture's config their own way, runs Probe on the App, and compares
// the result with Want. A surface that differs on purpose changes its Want
// by name, so the difference is written down (#705).
package surfacestest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra/host"
)

// Fixture is one config, one workspace file and one workspace, whose model is
// a scripted server in this process.
type Fixture struct {
	// Dir holds config.json and workspace.json, named as the coding agent
	// expects them.
	Dir string
	// Root is the workspace. It has an AGENTS.md, a long file and a skill.
	Root string

	mu   sync.Mutex
	reqs []request
}

type request struct {
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

// calls are the scripted model's steps before it answers. The file is long
// enough to offload, and the third listing trips a stuck detector at its
// default.
var calls = [][2]string{
	{"read_file", `{"path":"long.txt"}`},
	{"list_files", `{}`},
	{"list_files", `{}`},
	{"list_files", `{}`},
}

// ConfigPath and WorkspacePath are the fixture's two files.
func (f *Fixture) ConfigPath() string    { return filepath.Join(f.Dir, "config.json") }
func (f *Fixture) WorkspacePath() string { return filepath.Join(f.Dir, "workspace.json") }

// NewFixture writes the files and starts the scripted model. In a turn the
// model reads long.txt, lists the files three times, then answers.
func NewFixture(t *testing.T) *Fixture {
	t.Helper()
	f := &Fixture{Dir: t.TempDir(), Root: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(f.ConfigPath(), fmt.Sprintf(`{
  "instructions": "Fixture instructions.",
  "approval": {"mode": "read-only-auto"},
  "stuck": {},
  "offload": {"thresholdBytes": 2000},
  "connections": {"active": "one", "connections": {
    "one": {"baseUrl": %[1]q, "model": "model-one"},
    "two": {"baseUrl": %[1]q, "model": "model-two"}
  }}
}`, srv.URL))
	write(f.WorkspacePath(), `{"plan": true, "slots": [{"name": "findings", "description": "what you found"}], "skills": {"dirs": ["skills"]}}`)
	write(filepath.Join(f.Root, "AGENTS.md"), "Never edit the tests.")
	write(filepath.Join(f.Root, "skills", "greet", "SKILL.md"), "---\nname: greet\ndescription: says hello\n---\nSay hello.\n")
	write(filepath.Join(f.Root, "long.txt"), strings.Repeat("a line of text\n", 400))
	return f
}

func (f *Fixture) serve(w http.ResponseWriter, r *http.Request) {
	var req request
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	n := len(f.reqs)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	if n <= len(calls) {
		name, args := calls[n-1][0], calls[n-1][1]
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n", n, name, args)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
	} else {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// Built is what Probe can see of an App.
type Built struct {
	// Tools are the tools the model is offered.
	Tools []string
	// Commands are the slash commands.
	Commands []string
	// Connections are the names /provider lists.
	Connections []string
	// Prompt says which of the fixture's sources reached the system prompt.
	Prompt []string
	// StuckNotes is how many notes the model got after repeating itself.
	StuckNotes int
	// Offloaded is whether the long file came back as a stub.
	Offloaded bool
}

// Probe runs a turn on app and reports what the App is made of.
func (f *Fixture) Probe(t *testing.T, app *host.App) Built {
	t.Helper()
	f.mu.Lock()
	f.reqs = nil
	f.mu.Unlock()
	if err := app.RunTurn(context.Background(), "read long.txt"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) != len(calls)+1 {
		t.Fatalf("the model got %d requests, want %d", len(f.reqs), len(calls)+1)
	}
	var b Built
	first, last := f.reqs[0], f.reqs[len(f.reqs)-1]
	for _, tool := range first.Tools {
		b.Tools = append(b.Tools, tool.Function.Name)
	}
	slices.Sort(b.Tools)
	var system strings.Builder
	for _, m := range first.Messages {
		if m.Role == "system" {
			system.WriteString(m.Content + "\n")
		}
	}
	for _, src := range []struct{ name, text string }{
		{"config", "Fixture instructions."},
		{"AGENTS.md", "Never edit the tests."},
		{"skills", "says hello"},
	} {
		if strings.Contains(system.String(), src.text) {
			b.Prompt = append(b.Prompt, src.name)
		}
	}
	for _, m := range last.Messages {
		if m.Role == "system" && strings.Contains(m.Content, "Try a different approach") {
			b.StuckNotes++
		}
		if m.Role == "tool" && strings.Contains(m.Content, "read_tool_result") {
			b.Offloaded = true
		}
	}
	b.Commands = app.Commands().Names()
	slices.Sort(b.Commands)
	b.Connections, _ = app.Providers()
	return b
}

// Want is what every surface builds from the fixture.
func Want() Built {
	return Built{
		Tools: []string{"add_folder", "apply_patch", "delete_file", "edit_file", "list_files", "load_skill", "read_file",
			"read_tool_result", "search_files", "update_plan", "write_file", "write_slot"},
		Commands: []string{"add-dir", "approve", "checkpoints", "compact-at", "fork", "health", "history", "memory", "provider",
			"quit", "resume", "servers", "session", "sessions", "tasks", "tools", "undo"},
		Connections: []string{"one", "two"},
		Prompt:      []string{"config", "AGENTS.md", "skills"},
		StuckNotes:  1,
		Offloaded:   true,
	}
}

// Check fails t for each field of got that differs from want.
func Check(t *testing.T, got, want Built) {
	t.Helper()
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := range g.NumField() {
		if a, b := g.Field(i).Interface(), w.Field(i).Interface(); !reflect.DeepEqual(a, b) {
			t.Errorf("%s = %v, want %v", g.Type().Field(i).Name, a, b)
		}
	}
}
