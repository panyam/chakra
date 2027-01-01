package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// runRepeatTurn runs a turn in which the model calls today twice, gets the
// same date twice, then answers. It returns the turn's error, the stuck
// events and the model requests.
func runRepeatTurn(t *testing.T, stuck *StuckDetectorConfig, edits ...func(*Config)) (error, []agent.Event, []agent.ProviderRequest) {
	t.Helper()
	ts := startTestServer(t)
	call := func(id string) chakratest.StubTurn {
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "today", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	}
	stub := chakratest.NewStubProvider(call("c1"), call("c2"), chakratest.StubTurn{Text: "done"})
	cfg := testConfig(ts.URL)
	cfg.Stuck = stuck
	for _, edit := range edits {
		edit(cfg)
	}
	log := &runnerEventLog{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""),
		WithProvider(stub), WithToolSource("clock", nowSource(t, "today")), WithObserver(log))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	turnErr := app.RunTurn(context.Background(), "what day is it")
	log.mu.Lock()
	defer log.mu.Unlock()
	var found []agent.Event
	for _, ev := range log.events {
		if ev.RunnerEvent.Kind == agent.EventStuck {
			found = append(found, ev.RunnerEvent)
		}
	}
	return turnErr, found, stub.Requests()
}

func offers(req agent.ProviderRequest, name string) bool {
	return slices.ContainsFunc(req.Tools, func(d core.ToolDef) bool { return d.Name == name })
}

func TestStuckConfigPolicies(t *testing.T) {
	for _, tc := range []struct {
		policy string
		check  func(t *testing.T, third agent.ProviderRequest)
	}{
		{"", func(t *testing.T, third agent.ProviderRequest) {
			last := third.Messages[len(third.Messages)-1]
			if last.Role != agent.RoleSystem || !strings.Contains(last.Text, "Doing it again") {
				t.Errorf("third call ends with %s %q, want the stuck note", last.Role, last.Text)
			}
		}},
		{"collapse", func(t *testing.T, third agent.ProviderRequest) {
			if n := toolResultCount(third); n != 1 {
				t.Errorf("third call has %d tool results, want 1 after the collapse", n)
			}
		}},
		{"drop-tools", func(t *testing.T, third agent.ProviderRequest) {
			if offers(third, "today") {
				t.Error("third call still offers today")
			}
		}},
	} {
		t.Run("policy="+tc.policy, func(t *testing.T) {
			err, stuck, reqs := runRepeatTurn(t, &StuckDetectorConfig{Repeats: 2, Policy: tc.policy})
			if err != nil {
				t.Fatal(err)
			}
			if len(stuck) != 1 || stuck[0].Stuck.Pattern != agent.StuckRepeat {
				t.Fatalf("stuck events %+v, want one repeat", stuck)
			}
			if len(reqs) != 3 {
				t.Fatalf("%d model calls, want 3", len(reqs))
			}
			tc.check(t, reqs[2])
		})
	}
}

// Spotlight puts a new random marker around each result. The turn still
// repeats itself, so every stuck setting finds it.
func TestStuckConfigWithSpotlight(t *testing.T) {
	for name, tc := range map[string]struct {
		stuck       StuckDetectorConfig
		toolResults int
	}{
		"note":          {StuckDetectorConfig{Repeats: 2}, 2},
		"collapse":      {StuckDetectorConfig{Repeats: 2, Policy: "collapse"}, 1},
		"ignoreTimings": {StuckDetectorConfig{Repeats: 2, IgnoreTimings: true}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			err, stuck, reqs := runRepeatTurn(t, &tc.stuck, func(cfg *Config) { cfg.Spotlight = &SpotlightConfig{} })
			if err != nil {
				t.Fatal(err)
			}
			if len(stuck) != 1 || stuck[0].Stuck.Pattern != agent.StuckRepeat {
				t.Fatalf("stuck events %+v, want one repeat", stuck)
			}
			if n := toolResultCount(reqs[2]); n != tc.toolResults {
				t.Errorf("third call has %d tool results, want %d", n, tc.toolResults)
			}
			for _, m := range reqs[2].Messages {
				if m.Role == agent.RoleTool && !hostMarkerRe.MatchString(m.Text) {
					t.Errorf("the model got a result with no marker: %q", m.Text)
				}
			}
		})
	}
}

func TestStuckConfigStopEndsTheTurn(t *testing.T) {
	err, stuck, reqs := runRepeatTurn(t, &StuckDetectorConfig{Repeats: 2, Policy: "stop"})
	if !errors.Is(err, agent.ErrTurnStopped) {
		t.Fatalf("turn error %v, want ErrTurnStopped", err)
	}
	if len(stuck) != 1 || len(reqs) != 2 {
		t.Fatalf("%d stuck events and %d model calls, want 1 and 2", len(stuck), len(reqs))
	}
}

func TestWithoutStuckConfigTurnIsUnchanged(t *testing.T) {
	err, stuck, reqs := runRepeatTurn(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stuck) != 0 || len(reqs) != 3 {
		t.Fatalf("%d stuck events and %d model calls, want 0 and 3", len(stuck), len(reqs))
	}
	if n := toolResultCount(reqs[2]); n != 2 || !offers(reqs[2], "today") {
		t.Errorf("third call has %d tool results and today offered %v, want 2 and true", n, offers(reqs[2], "today"))
	}
}

func TestStuckConfigFromAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agentchat.json")
	body := `{"model":{"baseUrl":"http://unused","model":"stub"},"stuck":{"repeats":4,"window":6,"windowRepeats":2,"policy":"collapse"}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	want := StuckDetectorConfig{Repeats: 4, Window: 6, WindowRepeats: 2, Policy: "collapse"}
	if cfg.Stuck == nil || *cfg.Stuck != want {
		t.Fatalf("Stuck = %+v, want %+v", cfg.Stuck, want)
	}
}

func TestStuckConfigRefusesAnUnknownPolicy(t *testing.T) {
	for _, policy := range []string{"route", "Note", "collapse,note"} {
		cfg := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}, Stuck: &StuckDetectorConfig{Policy: policy}}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), `"drop-tools"`) {
			t.Errorf("Validate with policy %q: err = %v, want the list of policies", policy, err)
		}
	}
	cfg := testConfig("http://unused/mcp")
	cfg.Stuck = &StuckDetectorConfig{Policy: "route"}
	if _, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider())); err == nil {
		t.Error("NewApp accepted policy route")
	}
}
