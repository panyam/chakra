// Behavior checks for #661. The exercise copies this file into host/ after
// the agent stops. It uses only names that exist at the base commit, plus
// the "stuck" config key the issue gives, so any fix that behaves right
// passes, whatever it names its own types.
package host_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

type checkObserver struct {
	mu     sync.Mutex
	events []host.HostEvent
}

func (o *checkObserver) On(ev host.HostEvent) {
	o.mu.Lock()
	o.events = append(o.events, ev)
	o.mu.Unlock()
}

func (o *checkObserver) all() []host.HostEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]host.HostEvent(nil), o.events...)
}

func checkConfig(t *testing.T) *host.Config {
	t.Helper()
	ts := httptest.NewServer(testutil.NewTestServer().Handler(server.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)
	return &host.Config{
		Model:   host.ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []host.ServerConfig{{ID: "test", URL: ts.URL + "/mcp"}},
	}
}

func checkRun(t *testing.T, cfg *host.Config, turns ...chakratest.StubTurn) *checkObserver {
	t.Helper()
	obs := &checkObserver{}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""),
		host.WithProvider(chakratest.NewStubProvider(turns...)), host.WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	return obs
}

func call(id, name, args string) agent.ToolCall {
	return agent.ToolCall{ID: id, Name: name, Args: core.NewRawJSON(json.RawMessage(args))}
}

// childEchoSources returns the ToolSource of every sub-agent event about a
// call to echo, the test server's tool.
func childEchoSources(t *testing.T, obs *checkObserver) []string {
	t.Helper()
	var got []string
	for _, ev := range obs.all() {
		if ev.Kind != host.HostSubAgentEvent {
			continue
		}
		if c := ev.SubAgent.Event.ToolCall; c != nil && strings.HasSuffix(c.Name, "echo") {
			got = append(got, ev.ToolSource)
		}
	}
	if len(got) == 0 {
		t.Fatal("no sub-agent event about the echo call")
	}
	return got
}

// TestCheckSubAgentToolSource: a sub-agent calls the server's tool, and its
// tool events say the call went to server "test".
func TestCheckSubAgentToolSource(t *testing.T) {
	cfg := checkConfig(t)
	cfg.SubAgents = []host.SubAgentConfig{{Name: "helper", Description: "helps"}}
	obs := checkRun(t, cfg,
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1", "helper", `{"task":"look"}`)}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1", "echo", `{"message":"hi"}`)}},
		chakratest.StubTurn{Text: "child done"},
		chakratest.StubTurn{Text: "done"},
	)
	for _, src := range childEchoSources(t, obs) {
		if src != "test" {
			t.Errorf("sub-agent echo event: ToolSource %q, want \"test\"", src)
		}
	}
}

// TestCheckFanOutToolSource: a fan-out member calls the server's tool, and
// its tool events say the call went to server "test".
func TestCheckFanOutToolSource(t *testing.T) {
	cfg := checkConfig(t)
	cfg.FanOut = []host.FanOutGroupConfig{{
		Name: "ask_all", Description: "ask everyone",
		Members: []host.SubAgentConfig{{Name: "rev1", Description: "one"}},
	}}
	obs := checkRun(t, cfg,
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1", "ask_all", `{"task":"look"}`)}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1", "echo", `{"message":"hi"}`)}},
		chakratest.StubTurn{Text: "member done"},
		chakratest.StubTurn{Text: "done"},
	)
	for _, src := range childEchoSources(t, obs) {
		if src != "test" {
			t.Errorf("fan-out member echo event: ToolSource %q, want \"test\"", src)
		}
	}
}

// TestCheckStuckBlock: a config file with an empty "stuck" block turns the
// detector on, and a model that repeats one call gets a stuck event.
func TestCheckStuckBlock(t *testing.T) {
	cfg := checkConfig(t)
	if err := json.Unmarshal([]byte(`{"stuck": {}}`), cfg); err != nil {
		t.Fatalf(`a config with "stuck": {} doesn't load: %v`, err)
	}
	turns := []chakratest.StubTurn{}
	for i := range 4 {
		turns = append(turns, chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c"+string(rune('1'+i)), "echo", `{"message":"same"}`)}})
	}
	turns = append(turns, chakratest.StubTurn{Text: "done"})
	obs := checkRun(t, cfg, turns...)
	for _, ev := range obs.all() {
		if ev.Kind == host.HostRunnerEvent && ev.RunnerEvent.Kind == agent.EventStuck {
			return
		}
	}
	t.Error("four identical steps with \"stuck\": {} in the config produced no stuck event")
}
