package hostclient

import (
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

func TestFoldTool(t *testing.T) {
	ev := func(k agent.EventKind, id string) host.HostEvent {
		return host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: agent.Event{Kind: k, ToolCall: &agent.ToolCall{ID: id, Name: "tool-" + id}}}
	}
	failed := ev(agent.EventToolEnd, "is-error")
	failed.RunnerEvent.ToolResult = &core.ToolResult{IsError: true}
	broke := ev(agent.EventToolError, "error")
	broke.RunnerEvent.Error = "it broke"
	turn := host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTurnBegin}}

	var calls []ToolCall
	open := map[string]int{}
	for _, e := range []host.HostEvent{
		turn, // an earlier server died in this turn, so "lost" has no end
		ev(agent.EventToolBegin, "lost"),
		turn,
		ev(agent.EventToolBegin, "done"), ev(agent.EventToolBegin, "is-error"), ev(agent.EventToolBegin, "error"),
		ev(agent.EventToolBegin, "denied"), ev(agent.EventToolBegin, "cancelled"), ev(agent.EventToolBegin, "down"),
		ev(agent.EventToolCancelled, "cancelled"), ev(agent.EventToolUnavailable, "down"), ev(agent.EventToolDenied, "denied"),
		broke, failed, ev(agent.EventToolEnd, "done"),
		{Kind: host.HostTurnDone},
		turn,
		ev(agent.EventToolBegin, "done"), // the same id again, in a new turn
	} {
		calls = foldTool(calls, open, e)
	}
	want := []struct {
		id string
		st ToolStatus
	}{{"lost", ToolCancelled}, {"done", ToolDone}, {"is-error", ToolFailed}, {"error", ToolFailed}, {"denied", ToolDenied}, {"cancelled", ToolCancelled}, {"down", ToolFailed}, {"done", ToolRunning}}
	if len(calls) != len(want) {
		t.Fatalf("%d calls, want %d: %+v", len(calls), len(want), calls)
	}
	for i, w := range want {
		if calls[i].ID != w.id || calls[i].Status != w.st {
			t.Errorf("call %d = %s %s, want %s %s", i, calls[i].ID, calls[i].Status, w.id, w.st)
		}
	}
	if calls[3].Reason != "it broke" {
		t.Errorf("the failed call's reason = %q", calls[3].Reason)
	}
}
