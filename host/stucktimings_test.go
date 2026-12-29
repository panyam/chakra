package host

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// Imagine the agent running go test ./... three times before fixing
// anything. Each run fails the same way, but the timings differ, so the
// default key sees three different results. IgnoreTimings strips the
// timings, so the three runs count as one repeat.
func TestStuckKeyIgnoresTimings(t *testing.T) {
	rec := func(out string) agent.StepRecord {
		return agent.StepRecord{
			Assistant: agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "c1", Name: "shell", Args: core.NewRawJSON([]byte(`{"command":["go","test","./..."]}`))}}},
			Results:   []agent.Message{{Role: agent.RoleTool, ToolCallID: "c1", Text: out}},
		}
	}
	a := rec("--- FAIL: TestSum (0.00s)\n    stats_test.go:9: got 5, want 6\nFAIL\nFAIL\tfixture/stats\t0.214s\nok  \tfixture/fmtx\t(cached)\nexit status 1 after 1.32s")
	b := rec("--- FAIL: TestSum (0.01s)\n    stats_test.go:9: got 5, want 6\nFAIL\nFAIL\tfixture/stats\t0.187s\nok  \tfixture/fmtx\t(cached)\nexit status 1 after 950ms")
	c := rec("--- FAIL: TestSum (0.00s)\n    stats_test.go:9: got 4, want 6\nFAIL\nFAIL\tfixture/stats\t0.214s\nok  \tfixture/fmtx\t(cached)\nexit status 1 after 1.32s")

	da, _ := agent.DefaultStuckKey(a)
	db, _ := agent.DefaultStuckKey(b)
	if da.Result == db.Result {
		t.Fatalf("control: the default key already ignores timings, so this test proves nothing")
	}
	ka, ok := stuckKeyIgnoringTimings(a)
	kb, _ := stuckKeyIgnoringTimings(b)
	kc, _ := stuckKeyIgnoringTimings(c)
	if !ok || ka.Call != kb.Call || ka.Result != kb.Result {
		t.Errorf("runs that differ only in timings keyed differently:\n%+v\n%+v", ka, kb)
	}
	if ka.Result == kc.Result {
		t.Errorf("a different failure keyed the same")
	}
	if _, ok := stuckKeyIgnoringTimings(agent.StepRecord{Assistant: agent.Message{Role: agent.RoleAssistant, Text: "done"}}); ok {
		t.Errorf("a step with no tool call was keyed")
	}
}

func TestIgnoreTimingsReachesTheDetector(t *testing.T) {
	for _, tc := range []struct {
		ignore bool
		want   int
	}{{false, 0}, {true, 1}} {
		n := 0
		fs := agent.NewFuncSource()
		if err := agent.AddFunc(fs, "tests", "runs the tests", func(context.Context, struct{}) (string, error) {
			n++
			return fmt.Sprintf("FAIL in 0.%d1s", n), nil
		}, agent.ReadOnly()); err != nil {
			t.Fatal(err)
		}
		call := func(id string) chakratest.StubTurn {
			return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "tests", Args: core.NewRawJSON([]byte(`{}`))}}}
		}
		log := &runnerEventLog{}
		app, err := NewApp(&Config{Stuck: &StuckDetectorConfig{Repeats: 2, IgnoreTimings: tc.ignore}}, io.Discard, strings.NewReader(""),
			WithProvider(chakratest.NewStubProvider(call("c1"), call("c2"), chakratest.StubTurn{Text: "done"})),
			WithToolSource("tests", fs), WithObserver(log))
		if err != nil {
			t.Fatal(err)
		}
		if err := app.RunTurn(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		app.Close()
		found := 0
		for _, ev := range log.events {
			if ev.RunnerEvent.Kind == agent.EventStuck {
				found++
			}
		}
		if found != tc.want {
			t.Errorf("ignoreTimings %v: %d findings, want %d", tc.ignore, found, tc.want)
		}
	}
}
