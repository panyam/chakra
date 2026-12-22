package host

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func TestToolEventsNameTheOwningSource(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].ToolPrefix = "booking_"
	args := core.NewRawJSON(json.RawMessage(`{"message":"hi"}`))
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "booking_echo", Args: args},
			{ID: "c2", Name: "today", Args: core.NewRawJSON(json.RawMessage(`{}`))},
			{ID: "c3", Name: "made_up", Args: core.NewRawJSON(json.RawMessage(`{}`))},
		}},
		chakratest.StubTurn{Text: "done"},
	)
	log := &runnerEventLog{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""),
		WithProvider(stub), WithToolSource("clock", nowSource(t, "today")), WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"booking_echo": "test", "today": "clock", "made_up": ""}
	log.mu.Lock()
	defer log.mu.Unlock()
	seen := map[string]int{}
	for _, ev := range log.events {
		call := ev.RunnerEvent.ToolCall
		if call == nil {
			if ev.ToolSource != "" {
				t.Errorf("%s event without a call has ToolSource %q", ev.RunnerEvent.Kind, ev.ToolSource)
			}
			continue
		}
		seen[call.Name]++
		if ev.ToolSource != want[call.Name] {
			t.Errorf("%s %s: ToolSource %q, want %q", ev.RunnerEvent.Kind, call.Name, ev.ToolSource, want[call.Name])
		}
	}
	for name := range want {
		if seen[name] < 2 {
			t.Errorf("%s had %d tool events, want begin and an outcome", name, seen[name])
		}
	}
}

// childOwners maps "scope name" to the ToolSource values on that child's
// tool events, and counts the events.
func childOwners(t *testing.T, obs *collectObserver) (map[string][]string, int) {
	t.Helper()
	got := map[string][]string{}
	n := 0
	for _, ev := range obs.kinds(HostSubAgentEvent) {
		call := ev.SubAgent.Event.ToolCall
		if call == nil {
			if ev.ToolSource != "" {
				t.Errorf("%s event without a call has ToolSource %q", ev.SubAgent.Event.Kind, ev.ToolSource)
			}
			continue
		}
		n++
		k := ev.SubAgent.Scope + " " + call.Name
		got[k] = append(got[k], ev.ToolSource)
	}
	return got, n
}

// checkOwners fails unless each key in want has at least a begin and an
// outcome event, all with the wanted ToolSource.
func checkOwners(t *testing.T, got map[string][]string, want map[string]string) {
	t.Helper()
	for k, w := range want {
		if len(got[k]) < 2 {
			t.Errorf("%s: %d tool events, want begin and an outcome", k, len(got[k]))
		}
		for _, g := range got[k] {
			if g != w {
				t.Errorf("%s: ToolSource %q, want %q", k, g, w)
			}
		}
	}
}

func TestSubAgentToolEventsNameTheOwningSource(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].ToolPrefix = "booking_"
	cfg.SubAgents = []SubAgentConfig{{Name: "helper", Description: "helps"}}
	echo := core.NewRawJSON(json.RawMessage(`{"message":"hi"}`))
	empty := core.NewRawJSON(json.RawMessage(`{}`))
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "helper", Args: core.NewRawJSON(json.RawMessage(`{"task":"look"}`))},
		}},
		// The child numbers its calls from c1 too.
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "booking_echo", Args: echo},
			{ID: "c2", Name: "made_up", Args: empty},
		}},
		chakratest.StubTurn{Text: "child done"},
		chakratest.StubTurn{Text: "done"},
	)
	obs := &collectObserver{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	got, _ := childOwners(t, obs)
	checkOwners(t, got, map[string]string{"helper booking_echo": "test", "helper made_up": ""})

	mainOwner, _ := app.ownerOf(agent.ToolCall{Name: "helper"})
	if mainOwner == "" || mainOwner == "test" {
		t.Fatalf("main agent's helper tool resolves to %q", mainOwner)
	}
	for _, ev := range obs.kinds(HostRunnerEvent) {
		if call := ev.RunnerEvent.ToolCall; call != nil && ev.ToolSource != mainOwner {
			t.Errorf("main %s %s: ToolSource %q, want %q", ev.RunnerEvent.Kind, call.Name, ev.ToolSource, mainOwner)
		}
	}
}

func TestFanOutMemberToolEventsNameTheOwningSource(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.FanOut = []FanOutGroupConfig{{
		Name: "ask_all", Description: "ask everyone",
		Members: []SubAgentConfig{{Name: "rev1", Description: "one"}},
	}}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "ask_all", Args: core.NewRawJSON(json.RawMessage(`{"task":"look"}`))},
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "echo", Args: core.NewRawJSON(json.RawMessage(`{"message":"hi"}`))},
		}},
		chakratest.StubTurn{Text: "member done"},
		chakratest.StubTurn{Text: "done"},
	)
	obs := &collectObserver{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	got, _ := childOwners(t, obs)
	var scope string
	for k := range got {
		if strings.HasSuffix(k, " echo") {
			scope = strings.TrimSuffix(k, " echo")
		}
	}
	if scope == "" {
		t.Fatalf("no member echo events: %v", got)
	}
	checkOwners(t, got, map[string]string{scope + " echo": "test"})
}

func TestTeamMemberToolEventsNameTheOwningSource(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Team = &HostTeamConfig{
		Start: "triage",
		Members: []TeamMemberConfig{
			{SubAgentConfig: SubAgentConfig{Name: "triage"}, HandoffTo: []string{"specialist"}},
			{SubAgentConfig: SubAgentConfig{Name: "specialist"}},
		},
	}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			{ID: "c1", Name: "echo", Args: core.NewRawJSON(json.RawMessage(`{"message":"hi"}`))},
		}},
		transferCall("c2", "specialist"),
		chakratest.StubTurn{Text: "specialist answers"},
	)
	obs := &collectObserver{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	got, _ := childOwners(t, obs)
	checkOwners(t, got, map[string]string{"triage echo": "test", "triage transfer_to_specialist": ""})
}
