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
