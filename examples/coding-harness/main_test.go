package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

func TestExerciseMatchesExpected(t *testing.T) {
	run, err := exercise(context.Background(), options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range run.unexpected() {
		_, pinned := expectedFailures[id]
		t.Errorf("%s: pinned=%v but pass=%v (%s)", id, pinned, run.outcomes[id].pass, run.outcomes[id].detail)
	}
	// The fixture's point is that the sandbox blocks this script. Elsewhere a
	// stand-in runs it unconfined.
	if runtime.GOOS == "darwin" {
		out := ""
		for _, ev := range run.result.events {
			if e := ev.RunnerEvent; ev.Kind == host.HostRunnerEvent && e.Kind == agent.EventToolEnd && e.ToolCall != nil && e.ToolCall.ID == hookCall {
				raw, _ := json.Marshal(e.ToolResult)
				out = string(raw)
			}
		}
		if !strings.Contains(out, "sandbox blocking the command") {
			t.Errorf("the sandbox let the hook script run: %s", out)
		}
	}
	if !run.result.testsPassed {
		t.Errorf("fixture tests still fail after the scripted run:\n%s", run.result.testOutput)
	}
}
