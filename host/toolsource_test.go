package host

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

type nowIn struct{}

func nowSource(t *testing.T, names ...string) *agent.FuncSource {
	t.Helper()
	fs := agent.NewFuncSource()
	for _, name := range names {
		if err := agent.AddFunc(fs, name, "the current date", func(context.Context, nowIn) (string, error) {
			return "2026-12-21", nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return fs
}

type runnerEventLog struct {
	mu     sync.Mutex
	events []HostEvent
}

func (l *runnerEventLog) On(ev HostEvent) {
	if ev.Kind == HostRunnerEvent {
		l.mu.Lock()
		l.events = append(l.events, ev)
		l.mu.Unlock()
	}
}

func (l *runnerEventLog) toolEnds() []HostEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []HostEvent
	for _, ev := range l.events {
		if ev.RunnerEvent.Kind == agent.EventToolEnd {
			out = append(out, ev)
		}
	}
	return out
}

func TestWithToolSourceToolRunsInATurn(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "today", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		chakratest.StubTurn{Text: "done"},
	)
	log := &runnerEventLog{}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(stub), WithToolSource("shared", nowSource(t, "today")), WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "what day is it"); err != nil {
		t.Fatal(err)
	}
	ends := log.toolEnds()
	if len(ends) != 1 {
		t.Fatalf("%d tool-end events, want 1", len(ends))
	}
	e := ends[0].RunnerEvent
	if e.ToolCall.Name != "today" || e.ToolResult == nil || e.ToolResult.IsError {
		t.Fatalf("tool-end = %+v", e)
	}
	if got := e.ToolResult.Content[0].Text; got != "2026-12-21" {
		t.Errorf("result %q, want the source's answer", got)
	}
	defs, found, err := app.ServerTools(context.Background(), "shared")
	if err != nil || !found || len(defs) != 1 || defs[0].Name != "today" {
		t.Errorf("ServerTools(shared) = %v, %v, %v", defs, found, err)
	}
}

// The test server lists "echo", so a source tool named echo collides with it.
func TestWithToolSourceCollisionIsQualified(t *testing.T) {
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithToolSource("shared", nowSource(t, "echo")))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	res, err := app.Dispatch(context.Background(), "/tools")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range res.Tools {
		names = append(names, d.Name)
	}
	for _, want := range []string{"shared/echo", "test/echo"} {
		if !slices.Contains(names, want) {
			t.Errorf("/tools = %v, want %s", names, want)
		}
	}
	if slices.Contains(names, "echo") {
		t.Errorf("/tools = %v, bare echo should be qualified", names)
	}
}

func TestWithToolSourceReachesSubAgents(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.SubAgents = []SubAgentConfig{{Name: "helper", Description: "helps"}}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider()), WithToolSource("shared", nowSource(t, "today")))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	defs, err := app.servers.tools.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(defs, func(d core.ToolDef) bool { return d.Name == "today" }) {
		t.Errorf("sub-agent view lacks the source's tool: %v", defs)
	}
}

func TestWithToolSourceRefusesATakenID(t *testing.T) {
	ts := startTestServer(t)
	cases := map[string][]AppOption{
		"server id":  {WithToolSource("test", nowSource(t, "today"))},
		"twice":      {WithToolSource("shared", nowSource(t, "a")), WithToolSource("shared", nowSource(t, "b"))},
		"empty id":   {WithToolSource("", nowSource(t, "today"))},
		"slash":      {WithToolSource("a/b", nowSource(t, "today"))},
		"nil source": {WithToolSource("shared", nil)},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
				append(opts, WithProvider(chakratest.NewStubProvider()))...)
			if err == nil {
				app.Close()
				t.Fatal("NewApp succeeded, want an error")
			}
		})
	}
}
