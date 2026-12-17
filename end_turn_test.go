package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// endOnStop ends the turn when the echo is "stop", and lets anything else run.
var endOnStop = ToolMiddleware(func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
	if strings.Contains(string(info.Call.Args.Raw()), `"stop"`) {
		return nil, EndTurn("stopping")
	}
	return next(ctx, info)
})

func TestEndTurnFromMiddlewareEndsTheTurnWithNoFurtherModelCall(t *testing.T) {
	res, events, stub, err := runFree(t, RunnerConfig{}, []ToolMiddleware{endOnStop},
		echoCall("stop"), StubTurn{Text: "should not be asked"})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(stub.Requests()); n != 1 {
		t.Fatalf("%d model calls, want 1", n)
	}
	if res.Text != "" || res.FinishReason != FinishToolEnd || res.Steps != 1 {
		t.Errorf("text %q, finish %q, steps %d; want \"\", %q, 1", res.Text, res.FinishReason, res.Steps, FinishToolEnd)
	}
	if len(res.Messages) != 2 || res.Messages[1].Role != RoleTool || res.Messages[1].Text != "stopping" {
		t.Errorf("messages %+v; want the assistant call, then the tool result \"stopping\"", res.Messages)
	}
	ends := kindsOf(events, EventToolEnd)
	if len(ends) != 1 || toolResultText(ends[0].ToolResult) != "stopping" {
		t.Errorf("tool-end events %+v", ends)
	}
	turnEnds := kindsOf(events, EventTurnEnd)
	if len(turnEnds) != 1 || turnEnds[0].Result != res {
		t.Errorf("turn-end events %+v", turnEnds)
	}
}

// A tool can end the turn itself, even wrapped, and a call beside it in the
// same step still runs and is recorded.
func TestEndTurnFromAToolKeepsItsSiblingsResults(t *testing.T) {
	src := NewFuncSource()
	type in struct {
		Msg string `json:"msg"`
	}
	if err := AddFunc(src, "echo", "echoes msg", func(_ context.Context, i in) (string, error) {
		return "echo: " + i.Msg, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := AddFunc(src, "done", "ends the turn", func(_ context.Context, _ struct{}) (string, error) {
		return "", fmt.Errorf("wrapped: %w", EndTurn("finished"))
	}); err != nil {
		t.Fatal(err)
	}
	stub := NewStubProvider(StubTurn{ToolCalls: []ToolCall{
		{ID: "c1", Name: "echo", Args: core.NewRawJSON(json.RawMessage(`{"msg":"hi"}`))},
		{ID: "c2", Name: "done"},
	}}, StubTurn{Text: "should not be asked"})
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "q"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(stub.Requests()); n != 1 {
		t.Fatalf("%d model calls, want 1", n)
	}
	if res.FinishReason != FinishToolEnd {
		t.Errorf("finish %q", res.FinishReason)
	}
	got := map[string]string{}
	for _, m := range res.Messages {
		if m.Role == RoleTool {
			got[m.ToolCallID] = m.Text
		}
	}
	if got["c1"] != "echo: hi" || got["c2"] != "finished" {
		t.Errorf("tool results %v; want c1 \"echo: hi\" and c2 \"finished\"", got)
	}
}
