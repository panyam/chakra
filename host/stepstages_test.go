package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

var clockTime = regexp.MustCompile(`\d\d:\d\d:\d\d`)

// blankClock keys a step as DefaultStuckKey does, with clock times in the
// tool results blanked.
func blankClock(rec agent.StepRecord) (agent.StuckKey, bool) {
	rec.Results = append([]agent.Message(nil), rec.Results...)
	for i := range rec.Results {
		rec.Results[i].Text = clockTime.ReplaceAllString(rec.Results[i].Text, "")
	}
	return agent.DefaultStuckKey(rec)
}

// clockSource has one tool, now, whose answer moves by a second per call.
func clockSource(t *testing.T) *agent.FuncSource {
	t.Helper()
	var n atomic.Int64
	fs := agent.NewFuncSource()
	if err := agent.AddFunc(fs, "now", "the current time", func(context.Context, nowIn) (string, error) {
		return fmt.Sprintf("2026-12-21 10:00:%02d", n.Add(1)), nil
	}); err != nil {
		t.Fatal(err)
	}
	return fs
}

// runClockTurn runs a turn in which the model calls now twice, then answers.
// It returns the stuck events and the model requests.
func runClockTurn(t *testing.T, opts ...AppOption) ([]agent.Event, []agent.ProviderRequest) {
	t.Helper()
	ts := startTestServer(t)
	call := func(id string) chakratest.StubTurn {
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "now", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	}
	stub := chakratest.NewStubProvider(call("c1"), call("c2"), chakratest.StubTurn{Text: "done"})
	log := &runnerEventLog{}
	opts = append(opts, WithProvider(stub), WithToolSource("clock", clockSource(t)), WithObserver(log))
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "what time is it"); err != nil {
		t.Fatal(err)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	var stuck []agent.Event
	for _, ev := range log.events {
		if ev.RunnerEvent.Kind == agent.EventStuck {
			stuck = append(stuck, ev.RunnerEvent)
		}
	}
	return stuck, stub.Requests()
}

func toolResultCount(req agent.ProviderRequest) int {
	n := 0
	for _, m := range req.Messages {
		if m.Role == agent.RoleTool {
			n++
		}
	}
	return n
}

func TestWithStepStagesStuckDetectorWithCustomKey(t *testing.T) {
	stuck, reqs := runClockTurn(t, WithStepStages(agent.NewStuckDetector(agent.StuckConfig{
		Key:     blankClock,
		Repeats: 2,
		Policy:  agent.CollapseStuckSteps(blankClock),
	})))
	if len(stuck) != 1 || stuck[0].Stuck.Pattern != agent.StuckRepeat {
		t.Fatalf("stuck events = %+v, want one repeat", stuck)
	}
	if len(reqs) != 3 {
		t.Fatalf("%d model calls, want 3", len(reqs))
	}
	if got := toolResultCount(reqs[2]); got != 1 {
		t.Errorf("third call carried %d tool results, want 1 after the collapse", got)
	}
}

// The default key hashes the whole result, so a moving clock hides the repeat.
func TestWithStepStagesDefaultKeyMissesAMovingClock(t *testing.T) {
	stuck, reqs := runClockTurn(t, WithStepStages(agent.NewStuckDetector(agent.StuckConfig{Repeats: 2})))
	if len(stuck) != 0 {
		t.Errorf("stuck events = %+v, want none", stuck)
	}
	if got := toolResultCount(reqs[2]); got != 2 {
		t.Errorf("third call carried %d tool results, want 2", got)
	}
}

func TestWithoutStepStagesTurnIsUnchanged(t *testing.T) {
	stuck, reqs := runClockTurn(t)
	if len(stuck) != 0 {
		t.Errorf("stuck events = %+v, want none", stuck)
	}
	if got := toolResultCount(reqs[2]); got != 2 {
		t.Errorf("third call carried %d tool results, want 2", got)
	}
}
