package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func listedTools(t *testing.T, app *App) []string {
	t.Helper()
	res, err := app.Dispatch(context.Background(), "/tools")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range res.Tools {
		names = append(names, d.Name)
	}
	return names
}

func TestToolPrefixRenamesForTheModelAndStripsOnCall(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].ToolPrefix = "booking_"
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "booking_echo", Args: core.NewRawJSON(json.RawMessage(`{"message":"hi"}`))}}},
		chakratest.StubTurn{Text: "done"},
	)
	log := &runnerEventLog{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if names := listedTools(t, app); !slices.Contains(names, "booking_echo") || slices.Contains(names, "echo") {
		t.Errorf("/tools = %v, want booking_echo and no bare echo", names)
	}
	if err := app.RunTurn(context.Background(), "echo hi"); err != nil {
		t.Fatal(err)
	}
	ends := log.toolEnds()
	if len(ends) != 1 {
		t.Fatalf("%d tool-end events, want 1", len(ends))
	}
	e := ends[0].RunnerEvent
	if e.ToolCall.Name != "booking_echo" || e.ToolResult == nil || e.ToolResult.IsError {
		t.Fatalf("tool-end = %+v, want a successful booking_echo", e)
	}
	if got := e.ToolResult.Content[0].Text; !strings.Contains(got, "hi") {
		t.Errorf("result %q, want the server's echo", got)
	}
}

func TestToolPrefixesAvoidCollisionQualification(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers = []ServerConfig{
		{ID: "one", URL: ts.URL + "/mcp", ToolPrefix: "one_"},
		{ID: "two", URL: ts.URL + "/mcp", ToolPrefix: "two_"},
	}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	names := listedTools(t, app)
	for _, want := range []string{"one_echo", "two_echo"} {
		if !slices.Contains(names, want) {
			t.Errorf("/tools = %v, want %s", names, want)
		}
	}
	if slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "/") }) {
		t.Errorf("/tools = %v, want no qualified names", names)
	}
}

func TestToolPrefixDenyTakesTheServersName(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].ToolPrefix = "booking_"
	cfg.Servers[0].Deny = []string{"echo"}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if names := listedTools(t, app); slices.Contains(names, "booking_echo") {
		t.Errorf("/tools = %v, want booking_echo denied", names)
	}
}

func TestPrefixSourceRefusesANameWithoutThePrefix(t *testing.T) {
	src := &prefixSource{inner: nowSource(t, "today"), prefix: "clock_"}
	if _, err := src.Call(context.Background(), "today", nil); !errors.Is(err, agent.ErrUnknownTool) {
		t.Errorf("Call(today) err = %v, want ErrUnknownTool", err)
	}
	res, err := src.Call(context.Background(), "clock_today", nil)
	if err != nil || res.IsError {
		t.Errorf("Call(clock_today) = %+v, %v", res, err)
	}
}

func TestValidateToolPrefix(t *testing.T) {
	for prefix, ok := range map[string]bool{"booking_": true, "a.b-c": true, "a/b": false, "has space": false, strings.Repeat("x", 65): false} {
		cfg := &Config{Model: ModelConfig{BaseURL: "http://x", Model: "m"}, Servers: []ServerConfig{{ID: "s", URL: "http://x/mcp", ToolPrefix: prefix}}}
		if err := cfg.Validate(); (err == nil) != ok {
			t.Errorf("toolPrefix %q: Validate() = %v, want ok=%v", prefix, err, ok)
		}
	}
}
