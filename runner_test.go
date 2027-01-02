package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/panyam/mcpkit/core"
)

func collectEvents() (func(Event), *[]Event) {
	var events []Event
	return func(e Event) { events = append(events, e) }, &events
}

func kinds(events []Event) []EventKind {
	out := make([]EventKind, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}

func newRunner(t *testing.T, p Provider, src ToolSource) *Runner {
	t.Helper()
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: src, Instructions: "be helpful"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRunnerInstructionsFuncPerTurn verifies that InstructionsFunc overrides
// the static Instructions and is recomputed each turn. That dynamic system
// prompt lets eager skills from late-connecting servers appear on the next
// turn.
func TestRunnerInstructionsFuncPerTurn(t *testing.T) {
	stub := NewStubProvider(StubTurn{Text: "a"}, StubTurn{Text: "b"})
	turn := 0
	r, err := NewRunner(RunnerConfig{
		Provider:     stub,
		Instructions: "static",
		InstructionsFunc: func(context.Context) string {
			turn++
			return fmt.Sprintf("dynamic-%d", turn)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background(), []Message{{Role: RoleUser, Text: "one"}}, nil)
	r.Run(context.Background(), []Message{{Role: RoleUser, Text: "two"}}, nil)

	reqs := stub.Requests()
	if len(reqs) != 2 {
		t.Fatalf("want 2 requests, got %d", len(reqs))
	}
	if reqs[0].Instructions != "dynamic-1" {
		t.Errorf("turn 1 instructions = %q, want dynamic-1 (func overrides static)", reqs[0].Instructions)
	}
	if reqs[1].Instructions != "dynamic-2" {
		t.Errorf("turn 2 instructions = %q, want dynamic-2 (recomputed per turn)", reqs[1].Instructions)
	}
}

func TestRunnerSingleStepText(t *testing.T) {
	stub := NewStubProvider(StubTurn{Deltas: []Delta{
		{Kind: DeltaText, Text: "Hello "},
		{Kind: DeltaText, Text: "there"},
		{Kind: DeltaFinish, FinishReason: "stop"},
	}})
	emit, events := collectEvents()

	res, err := newRunner(t, stub, nil).Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Hello there" || res.Steps != 1 || res.FinishReason != "stop" {
		t.Fatalf("result = %+v", res)
	}
	want := []EventKind{EventTurnBegin, EventTextDelta, EventTextDelta, EventStep, EventTurnEnd}
	if fmt.Sprint(kinds(*events)) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", kinds(*events), want)
	}
	if len(res.Messages) != 1 || res.Messages[0].Role != RoleAssistant {
		t.Fatalf("messages = %+v", res.Messages)
	}
	if reqs := stub.Requests(); len(reqs[0].Tools) != 0 || reqs[0].Instructions != "be helpful" {
		t.Fatalf("request = %+v", reqs[0])
	}
}

func TestRunnerMultiStepToolLoopThreadsHistory(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "lookup", "looks up", func(ctx context.Context, in struct {
		Key string `json:"key"`
	}) (string, error) {
		return "value-for-" + in.Key, nil
	})

	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "lookup", Args: core.NewRawJSON(json.RawMessage(`{"key":"x"}`))}}},
		StubTurn{Text: "The value is value-for-x."},
	)
	emit, events := collectEvents()

	res, err := newRunner(t, stub, src).Run(context.Background(), []Message{{Role: RoleUser, Text: "get x"}}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 2 || res.Text != "The value is value-for-x." {
		t.Fatalf("result = %+v", res)
	}

	want := []EventKind{EventTurnBegin, EventStep, EventToolBegin, EventToolEnd, EventTextDelta, EventStep, EventTurnEnd}
	if fmt.Sprint(kinds(*events)) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", kinds(*events), want)
	}

	reqs := stub.Requests()
	second := reqs[1].Messages
	if len(second) != 3 {
		t.Fatalf("second request messages = %+v", second)
	}
	if second[1].Role != RoleAssistant || len(second[1].ToolCalls) != 1 {
		t.Fatalf("assistant threading = %+v", second[1])
	}
	if second[2].Role != RoleTool || second[2].ToolCallID != "c1" || second[2].Text != "value-for-x" {
		t.Fatalf("tool threading = %+v", second[2])
	}
	if len(res.Messages) != 3 {
		t.Fatalf("added messages = %d, want 3", len(res.Messages))
	}
	if reqs[1].Tools[0].Name != "lookup" {
		t.Fatalf("tools must be re-listed per step, got %+v", reqs[1].Tools)
	}
}

func TestRunnerParallelToolCallsRendezvous(t *testing.T) {
	first := make(chan struct{})
	second := make(chan struct{})
	src := NewFuncSource()
	AddFunc(src, "a", "", func(ctx context.Context, _ struct{}) (string, error) {
		close(first)
		select {
		case <-second:
			return "a-done", nil
		case <-time.After(2 * time.Second):
			return "", errors.New("tool a never saw tool b start: dispatch is serial")
		}
	})
	AddFunc(src, "b", "", func(ctx context.Context, _ struct{}) (string, error) {
		close(second)
		select {
		case <-first:
			return "b-done", nil
		case <-time.After(2 * time.Second):
			return "", errors.New("tool b never saw tool a start: dispatch is serial")
		}
	})

	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{
			{ID: "c1", Name: "a", Args: core.NewRawJSON(json.RawMessage(`{}`))},
			{ID: "c2", Name: "b", Args: core.NewRawJSON(json.RawMessage(`{}`))},
		}},
		StubTurn{Text: "both done"},
	)

	res, err := newRunner(t, stub, src).Run(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toolMsgs := res.Messages[1:3]
	if toolMsgs[0].ToolCallID != "c1" || toolMsgs[0].Text != "a-done" {
		t.Fatalf("call-order threading broken: %+v", toolMsgs)
	}
	if toolMsgs[1].ToolCallID != "c2" || toolMsgs[1].Text != "b-done" {
		t.Fatalf("call-order threading broken: %+v", toolMsgs)
	}
}

func TestRunnerDispatchErrorFedToModel(t *testing.T) {
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "no_such_tool", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "recovered"},
	)
	emit, events := collectEvents()

	res, err := newRunner(t, stub, NewFuncSource()).Run(context.Background(), nil, emit)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "recovered" {
		t.Fatalf("loop must continue past dispatch errors, got %+v", res)
	}
	var sawToolError bool
	for _, e := range *events {
		if e.Kind == EventToolError && strings.Contains(e.Error, "no_such_tool") {
			sawToolError = true
		}
		if e.Kind == EventToolEnd {
			t.Fatalf("dispatch failure must not emit tool-end: %+v", e)
		}
	}
	if !sawToolError {
		t.Fatalf("missing tool-error event: %v", kinds(*events))
	}
	toolMsg := stub.Requests()[1].Messages[1]
	if toolMsg.Role != RoleTool || !strings.Contains(toolMsg.Text, "tool call failed") {
		t.Fatalf("model must see the failure: %+v", toolMsg)
	}
}

func TestRunnerIsErrorResultIsToolEndNotToolError(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "flaky", "", func(ctx context.Context, _ struct{}) (string, error) {
		return "", errors.New("kaput")
	})
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "flaky", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "noted"},
	)
	emit, events := collectEvents()

	if _, err := newRunner(t, stub, src).Run(context.Background(), nil, emit); err != nil {
		t.Fatal(err)
	}
	var sawEnd bool
	for _, e := range *events {
		if e.Kind == EventToolError {
			t.Fatalf("IsError result must be tool-end, got tool-error: %+v", e)
		}
		if e.Kind == EventToolEnd {
			sawEnd = true
			if e.ToolResult == nil || !e.ToolResult.IsError {
				t.Fatalf("tool-end must carry the IsError result: %+v", e)
			}
		}
	}
	if !sawEnd {
		t.Fatal("missing tool-end event")
	}
	toolMsg := stub.Requests()[1].Messages[1]
	if !strings.Contains(toolMsg.Text, "tool reported an error") || !strings.Contains(toolMsg.Text, "kaput") {
		t.Fatalf("model must see the error marker: %+v", toolMsg)
	}
}

// unavailableSource returns ErrNotAvailableNow from Call, like a server that's
// unreachable right now. A tool that ran and failed is different. It reports
// via IsError, and FuncSource would convert it to a result.
type unavailableSource struct{}

func (unavailableSource) Tools(context.Context) ([]core.ToolDef, error) {
	return []core.ToolDef{{Name: "remote"}}, nil
}
func (unavailableSource) Call(context.Context, string, map[string]any) (*core.ToolResult, error) {
	return nil, fmt.Errorf("%w: server atlassian is down", ErrNotAvailableNow)
}

func TestRunnerToolUnavailableIsNonFatal(t *testing.T) {
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "remote", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "noted, I'll try later"},
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: unavailableSource{}})
	if err != nil {
		t.Fatal(err)
	}
	emit, events := collectEvents()
	res, err := r.Run(context.Background(), nil, emit)
	if err != nil {
		t.Fatalf("unavailable tool must not fail the turn: %v", err)
	}
	if res.Text != "noted, I'll try later" {
		t.Fatalf("turn must continue past the unavailable call, got %+v", res)
	}
	var sawUnavailable bool
	for _, e := range *events {
		if e.Kind == EventToolError {
			t.Fatalf("unavailable must be tool-unavailable, not tool-error: %+v", e)
		}
		if e.Kind == EventToolUnavailable {
			sawUnavailable = true
			if e.Error != "" || e.Reason == "" {
				t.Fatalf("must carry Reason not Error: %+v", e)
			}
		}
	}
	if !sawUnavailable {
		t.Fatalf("missing tool-unavailable event: %v", kinds(*events))
	}
	// the model sees the miss and can adapt
	toolMsg := stub.Requests()[1].Messages[1]
	if toolMsg.Role != RoleTool || !strings.Contains(toolMsg.Text, "server atlassian is down") {
		t.Fatalf("model must see the unavailable message: %+v", toolMsg)
	}
}

// TestRunnerStepCap pins the step-cap contract. The turn fails with
// ErrMaxSteps AND returns the partial result it built. So a caller can keep
// what the turn got through instead of starting the next turn blind (issue
// 109). The partial result is a prefix of the conversation, not a completed
// turn. Text is empty and only Messages/Usage/Steps are meaningful.
func TestRunnerStepCap(t *testing.T) {
	loop := StubTurn{ToolCalls: []ToolCall{{ID: "c", Name: "spin", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	stub := NewStubProvider(loop, loop, loop)
	src := NewFuncSource()
	AddFunc(src, "spin", "", func(ctx context.Context, _ struct{}) (string, error) { return "again", nil })

	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	emit, events := collectEvents()
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, emit)
	if !errors.Is(err, ErrMaxSteps) {
		t.Fatalf("want ErrMaxSteps, got %v", err)
	}
	last := (*events)[len(*events)-1]
	if last.Kind != EventError || !strings.Contains(last.Error, "max steps") {
		t.Fatalf("last event = %+v", last)
	}

	// The cap fired after step 3's tool results arrived. So the turn keeps
	// three paired rounds of assistant tool call and tool result.
	if res == nil {
		t.Fatal("step-capped turn returned no result; its messages are lost")
	}
	if res.Steps != 3 {
		t.Errorf("Steps = %d, want 3 (the cap)", res.Steps)
	}
	if len(res.Messages) != 6 {
		t.Fatalf("kept %d messages, want 6 (3 assistant + 3 tool): %+v", len(res.Messages), res.Messages)
	}
	for i, m := range res.Messages {
		want := RoleAssistant
		if i%2 == 1 {
			want = RoleTool
		}
		if m.Role != want {
			t.Fatalf("message %d role = %q, want %q: %+v", i, m.Role, want, res.Messages)
		}
	}
	if res.Messages[1].Text != "again" {
		t.Errorf("tool result lost its text: %+v", res.Messages[1])
	}
}

// A negative MaxSteps runs past the default of 8, with no note about steps that
// are left, and a hook sees that the next step isn't the last.
func TestRunnerWithNoStepLimit(t *testing.T) {
	stub := NewStubProvider(dumpCalls(20)...)
	var ended TurnEndInfo
	r, err := NewRunner(RunnerConfig{
		Provider: stub, Tools: bigTool(1), MaxSteps: -1, StepStages: []StepStage{StepBudgetStage(0)},
		TurnEnd: []TurnEndHook{func(_ context.Context, info TurnEndInfo) (TurnEndVerdict, error) {
			ended = info
			return TurnEndVerdict{}, nil
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, nil)
	if err != nil || res.Steps != 21 {
		t.Fatalf("res = %+v, err = %v, want all 21 steps", res, err)
	}
	if ended.StepsLeft <= 1 {
		t.Errorf("StepsLeft = %d, so a hook takes this for the last step", ended.StepsLeft)
	}
	for i, req := range stub.Requests() {
		for _, m := range req.Messages {
			if m.Role == RoleSystem && strings.HasPrefix(m.Text, "Step ") {
				t.Fatalf("request %d has a step note: %q", i+1, m.Text)
			}
		}
	}
}

// TestRunnerStepCapDropsUnpairedToolCall covers the other side of the cap.
// Imagine a turn killed mid-dispatch. It ends on an assistant message, and
// that message's tool calls have no tool results yet. A provider rejects that
// shape. So the partial result must be cut back to the last complete round
// before a caller threads it into history.
func TestRunnerStepCapDropsUnpairedToolCall(t *testing.T) {
	loop := StubTurn{ToolCalls: []ToolCall{{ID: "c", Name: "spin", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	stub := NewStubProvider(loop, loop, loop)
	src := NewFuncSource()
	AddFunc(src, "spin", "", func(ctx context.Context, _ struct{}) (string, error) { return "again", nil })

	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), nil, nil)
	if !errors.Is(err, ErrMaxSteps) || res == nil {
		t.Fatalf("setup: Run = (%+v, %v)", res, err)
	}
	// Simulate a turn cancelled while step N's calls were still in flight.
	// The accumulated messages end on the assistant that requested them.
	tail := res.Messages[:len(res.Messages)-1]
	if got := DropUnansweredToolCalls(tail); len(got) != len(tail)-1 {
		t.Fatalf("dropped to %d messages, want %d (only the trailing tool result): %+v", len(got), len(tail)-1, got)
	}
	// A well-formed prefix passes through untouched.
	if got := DropUnansweredToolCalls(res.Messages); len(got) != len(res.Messages) {
		t.Fatalf("well-formed prefix was truncated to %d, want %d: %+v", len(got), len(res.Messages), got)
	}
	if got := DropUnansweredToolCalls(nil); len(got) != 0 {
		t.Fatalf("nil history became %+v", got)
	}
}

// TestRunnerProviderFailureReturnsNoResult is the scope guard for issue 109.
// Only the step cap keeps its messages. A provider failure has no coherent
// prefix to thread. So it still returns a nil result, and the host still
// rolls the turn back.
func TestRunnerProviderFailureReturnsNoResult(t *testing.T) {
	stub := NewStubProvider(StubTurn{Err: errors.New("model down")})
	r := newRunner(t, stub, NewFuncSource())
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, nil)
	if err == nil {
		t.Fatal("want provider error")
	}
	if res != nil {
		t.Fatalf("provider failure returned a result %+v, want nil", res)
	}
}

// TestRunnerTreeBudgetReturnsNoResult keeps ErrTreeBudget out of the issue-109
// change. An aggregate budget failure still reports no result.
func TestRunnerTreeBudgetReturnsNoResult(t *testing.T) {
	loop := StubTurn{ToolCalls: []ToolCall{{ID: "c", Name: "spin", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	stub := NewStubProvider(loop, loop, loop)
	src := NewFuncSource()
	AddFunc(src, "spin", "", func(ctx context.Context, _ struct{}) (string, error) { return "again", nil })
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, MaxSteps: 20, TreeBudget: TreeBudget{MaxSteps: 2}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), nil, nil)
	if !errors.Is(err, ErrTreeBudget) {
		t.Fatalf("want ErrTreeBudget, got %v", err)
	}
	if res != nil {
		t.Fatalf("tree-budget failure returned a result %+v, want nil", res)
	}
}

type blockingStream struct{ ctx context.Context }

func (b *blockingStream) Recv() (Delta, error) {
	<-b.ctx.Done()
	return Delta{}, b.ctx.Err()
}
func (b *blockingStream) Close() error { return nil }

type blockingProvider struct{}

func (blockingProvider) Stream(ctx context.Context, req ProviderRequest) (Stream, error) {
	return &blockingStream{ctx: ctx}, nil
}
func (blockingProvider) Generate(ctx context.Context, req ProviderRequest) (*ProviderResponse, error) {
	return nil, errors.New("unused")
}

func TestRunnerCancellationAborts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	emit, events := collectEvents()
	_, err := newRunner(t, blockingProvider{}, nil).Run(ctx, nil, emit)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	last := (*events)[len(*events)-1]
	if last.Kind != EventError {
		t.Fatalf("last event = %+v", last)
	}
}

func TestRunnerThinkingMarkers(t *testing.T) {
	stub := NewStubProvider(StubTurn{Deltas: []Delta{
		{Kind: DeltaReasoning, Text: "hmm "},
		{Kind: DeltaReasoning, Text: "ok"},
		{Kind: DeltaText, Text: "answer"},
		{Kind: DeltaFinish, FinishReason: "stop"},
	}})
	emit, events := collectEvents()
	if _, err := newRunner(t, stub, nil).Run(context.Background(), nil, emit); err != nil {
		t.Fatal(err)
	}
	want := []EventKind{EventTurnBegin, EventThinkingBegin, EventThinkingDelta, EventThinkingDelta, EventThinkingEnd, EventTextDelta, EventStep, EventTurnEnd}
	if fmt.Sprint(kinds(*events)) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", kinds(*events), want)
	}
}

func TestRunnerUsageAggregation(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "t", "", func(ctx context.Context, _ struct{}) (string, error) { return "ok", nil })
	stub := NewStubProvider(
		StubTurn{Deltas: []Delta{
			{Kind: DeltaToolCallStart, Index: 0, ToolCallID: "c1", ToolName: "t", Text: "{}"},
			{Kind: DeltaFinish, FinishReason: "tool_calls"},
			{Kind: DeltaUsage, Usage: &Usage{InputTokens: 10, OutputTokens: 5}},
		}},
		StubTurn{Deltas: []Delta{
			{Kind: DeltaText, Text: "done"},
			{Kind: DeltaFinish, FinishReason: "stop"},
			{Kind: DeltaUsage, Usage: &Usage{InputTokens: 20, OutputTokens: 7}},
		}},
	)
	res, err := newRunner(t, stub, src).Run(context.Background(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage.InputTokens != 30 || res.Usage.OutputTokens != 12 {
		t.Fatalf("usage = %+v", res.Usage)
	}
}

func TestRunnerEventKindsJSONRoundTrip(t *testing.T) {
	events := []Event{
		{Kind: EventTurnBegin},
		{Kind: EventThinkingBegin, Step: 1},
		{Kind: EventThinkingDelta, Step: 1, Text: "hmm"},
		{Kind: EventThinkingEnd, Step: 1},
		{Kind: EventTextDelta, Step: 1, Text: "hi"},
		{Kind: EventToolBegin, Step: 1, ToolCall: &ToolCall{ID: "c", Name: "n", Args: core.NewRawJSON(json.RawMessage(`{}`))}},
		{Kind: EventToolEnd, Step: 1, ToolCall: &ToolCall{ID: "c", Name: "n", Args: core.NewRawJSON(json.RawMessage(`{}`))}, ToolResult: &core.ToolResult{Content: []core.Content{{Type: "text", Text: "ok"}}}},
		{Kind: EventToolError, Step: 1, ToolCall: &ToolCall{ID: "c", Name: "n", Args: core.NewRawJSON(json.RawMessage(`{}`))}, Error: "boom"},
		{Kind: EventToolDenied, Step: 1, ToolCall: &ToolCall{ID: "c", Name: "n", Args: core.NewRawJSON(json.RawMessage(`{}`))}, Reason: "declined by user"},
		{Kind: EventToolCancelled, Step: 1, ToolCall: &ToolCall{ID: "c", Name: "n", Args: core.NewRawJSON(json.RawMessage(`{}`))}, Reason: "cancelled by user"},
		{Kind: EventTurnEnd, Result: &TurnResult{Text: "done", Steps: 1, Usage: Usage{InputTokens: 1, OutputTokens: 2}}},
		{Kind: EventError, Error: "fatal"},
		{Kind: EventRecord, Record: &Record{Kind: "app.receipt", Data: core.NewRawJSON(json.RawMessage(`{"id":"m1"}`)), TurnID: "t1"}},
		{Kind: EventRecord, Record: &Record{Kind: "chakra.turn-done"}},
	}
	for _, e := range events {
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal %s: %v", e.Kind, err)
		}
		var back Event
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("unmarshal %s: %v", e.Kind, err)
		}
		raw2, err := json.Marshal(back)
		if err != nil {
			t.Fatalf("re-marshal %s: %v", e.Kind, err)
		}
		if string(raw) != string(raw2) {
			t.Fatalf("round-trip drift for %s: %s vs %s", e.Kind, raw, raw2)
		}
	}
}

// denyAll is ToolMiddleware that refuses every call with a fixed reason.
func denyAll(reason string) ToolMiddleware {
	return func(context.Context, ToolCallInfo, ToolCallFunc) (*core.ToolResult, error) {
		return nil, DenyTool(reason)
	}
}

func TestRunnerApprovalDeniedFeedsBackAndContinues(t *testing.T) {
	called := false
	src := NewFuncSource()
	AddFunc(src, "send_email", "sends mail", func(ctx context.Context, in struct {
		To string `json:"to"`
	}) (string, error) {
		called = true
		return "sent", nil
	})

	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "send_email", Args: core.NewRawJSON(json.RawMessage(`{"to":"a@b.c"}`))}}},
		StubTurn{Text: "I could not send it."},
	)
	emit, events := collectEvents()

	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{denyAll("declined by user")}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "email a@b.c"}}, emit)
	if err != nil {
		t.Fatal(err)
	}

	if called {
		t.Fatal("denied tool must not execute")
	}
	if res.Steps != 2 || res.Text != "I could not send it." {
		t.Fatalf("turn should continue past the denial: %+v", res)
	}

	// The denial shows up as a distinct event and as model-visible tool text.
	want := []EventKind{EventTurnBegin, EventStep, EventToolBegin, EventToolDenied, EventTextDelta, EventStep, EventTurnEnd}
	if fmt.Sprint(kinds(*events)) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", kinds(*events), want)
	}
	var denied *Event
	for i := range *events {
		if (*events)[i].Kind == EventToolDenied {
			denied = &(*events)[i]
		}
	}
	if denied == nil || denied.Reason != "declined by user" || denied.ToolCall.Name != "send_email" {
		t.Fatalf("tool-denied event = %+v", denied)
	}
	toolMsg := stub.Requests()[1].Messages[2]
	if toolMsg.Role != RoleTool || !strings.Contains(toolMsg.Text, "not permitted") || !strings.Contains(toolMsg.Text, "declined by user") {
		t.Fatalf("model-visible denial text = %+v", toolMsg)
	}
}

func TestRunnerApprovalAllowedRunsTool(t *testing.T) {
	called := false
	src := NewFuncSource()
	AddFunc(src, "read_status", "reads status", func(ctx context.Context, _ struct{}) (string, error) {
		called = true
		return "green", nil
	})
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "read_status", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "Status is green."},
	)
	emit, events := collectEvents()

	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src,
		ToolMiddleware: []ToolMiddleware{NewTieredApproval(WithDefaultMode(ModeAlwaysAllow)).WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "status?"}}, emit); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("allowed tool should execute")
	}
	want := []EventKind{EventTurnBegin, EventStep, EventToolBegin, EventToolEnd, EventTextDelta, EventStep, EventTurnEnd}
	if fmt.Sprint(kinds(*events)) != fmt.Sprint(want) {
		t.Fatalf("allowed path should reach tool-end: %v", kinds(*events))
	}
}

func TestRunnerStructuredFinalizesAfterTerminalText(t *testing.T) {
	schema := core.NewRawJSON(json.RawMessage(`{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"]}`))
	stub := NewStubProvider(
		StubTurn{Text: "The answer is 42."}, // terminal text (Stream)
		StubTurn{Text: `{"answer":42}`},     // finalizing coercion (Generate)
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, ResponseSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "what is the answer"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "The answer is 42." {
		t.Fatalf("text answer should be unchanged: %q", res.Text)
	}
	var got struct {
		Answer int `json:"answer"`
	}
	if err := res.Structured.Bind(&got); err != nil || got.Answer != 42 {
		t.Fatalf("structured = %s (bind err %v)", res.Structured.Raw(), err)
	}
	// The finalizing Generate consumed a second turn.
	if len(stub.Requests()) != 2 {
		t.Fatalf("want 2 provider calls (stream + finalize), got %d", len(stub.Requests()))
	}
	// The finalizing request includes the schema and offers no tools.
	fin := stub.Requests()[1]
	if fin.ResponseSchema.Len() == 0 || len(fin.Tools) != 0 {
		t.Fatalf("finalize request should set schema and no tools: %+v", fin)
	}
}

func TestRunnerNoSchemaSkipsFinalize(t *testing.T) {
	stub := NewStubProvider(StubTurn{Text: "plain answer"})
	r, err := NewRunner(RunnerConfig{Provider: stub})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Structured.Len() != 0 {
		t.Fatalf("no schema means no structured output: %s", res.Structured.Raw())
	}
	if len(stub.Requests()) != 1 {
		t.Fatalf("no schema means no finalize call, got %d calls", len(stub.Requests()))
	}
}

func TestRunnerStructuredRetriesInvalidJSON(t *testing.T) {
	schema := core.NewRawJSON(json.RawMessage(`{"type":"object"}`))
	stub := NewStubProvider(
		StubTurn{Text: "done"},            // terminal text
		StubTurn{Text: "not json at all"}, // first finalize: invalid
		StubTurn{Text: `{"ok":true}`},     // retry: valid
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, ResponseSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Structured.Raw()) != `{"ok":true}` {
		t.Fatalf("retry should have produced valid JSON, got %s", res.Structured.Raw())
	}
	if len(stub.Requests()) != 3 {
		t.Fatalf("want stream + 2 finalize attempts = 3 calls, got %d", len(stub.Requests()))
	}
}

func TestRunnerStructuredProviderErrorAbortsTurn(t *testing.T) {
	schema := core.NewRawJSON(json.RawMessage(`{"type":"object"}`))
	stub := NewStubProvider(
		StubTurn{Text: "done"},                    // terminal text
		StubTurn{Err: errors.New("upstream 500")}, // finalize fails
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, ResponseSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, nil); err == nil {
		t.Fatal("a failed structured finalize must abort the turn")
	}
}

func TestRunnerRequiresProvider(t *testing.T) {
	if _, err := NewRunner(RunnerConfig{}); err == nil {
		t.Fatal("want error for missing provider")
	}
}

func TestToolResultTextFallbacks(t *testing.T) {
	multi := &core.ToolResult{Content: []core.Content{{Type: "text", Text: "a"}, {Type: "text", Text: "b"}}}
	if got := toolResultText(multi); got != "a\nb" {
		t.Fatalf("multi-text = %q", got)
	}
	structured := &core.ToolResult{StructuredContent: map[string]any{"n": 1}}
	if got := toolResultText(structured); got != `{"n":1}` {
		t.Fatalf("structured = %q", got)
	}
	empty := &core.ToolResult{}
	if got := toolResultText(empty); got != "(empty result)" {
		t.Fatalf("empty = %q", got)
	}
}
