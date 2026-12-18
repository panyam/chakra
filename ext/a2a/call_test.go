package a2a

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func newAgent(t *testing.T, exec a2asrv.AgentExecutor, cfg Config) *Agent {
	t.Helper()
	r := newRemote(t, exec)
	cfg.URL = r.url
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 5 * time.Millisecond
	}
	a, err := NewAgent(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	return a
}

func call(t *testing.T, ctx context.Context, a *Agent, args map[string]any) *core.ToolResult {
	t.Helper()
	res, err := a.Call(ctx, "currency_agent", args)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	return res
}

func text(r *core.ToolResult) string { return r.Content[0].Text }

func TestACompletedTaskReturnsItsArtifactText(t *testing.T) {
	a := newAgent(t, endIn(spec.TaskStateCompleted, "10 USD = 9.2 EUR"), Config{})
	res := call(t, context.Background(), a, map[string]any{"task": "convert 10 USD to EUR"})
	if res.IsError || text(res) != "10 USD = 9.2 EUR" {
		t.Fatalf("result = %+v, want the artifact text", res)
	}
}

func TestAMessageReplyReturnsItsText(t *testing.T) {
	a := newAgent(t, replyWith("hello"), Config{})
	res := call(t, context.Background(), a, map[string]any{"task": "hi"})
	if res.IsError || text(res) != "hello" {
		t.Fatalf("result = %+v, want hello", res)
	}
}

func TestEachFailedEndingIsDistinct(t *testing.T) {
	cases := []struct {
		state spec.TaskState
		want  string
	}{
		{spec.TaskStateAuthRequired, "needs authorization"},
		{spec.TaskStateRejected, "rejected task"},
		{spec.TaskStateCanceled, "canceled task"},
		{spec.TaskStateFailed, "failed task"},
	}
	seen := map[string]bool{}
	for _, c := range cases {
		a := newAgent(t, endIn(c.state, "because reasons"), Config{})
		res := call(t, context.Background(), a, map[string]any{"task": "go"})
		got := text(res)
		if !res.IsError || !strings.Contains(got, c.want) || !strings.HasSuffix(got, ": because reasons") {
			t.Errorf("%s: result = %q (IsError %v), want IsError with %q and the remote's message", c.state, got, res.IsError, c.want)
		}
		seen[c.want] = true
	}
	if len(seen) != len(cases) {
		t.Fatalf("endings collapsed: %v", seen)
	}
}

func TestTheParentCanAnswerAnInputRequiredQuestion(t *testing.T) {
	exec := &scripted{run: func(_ context.Context, ec *a2asrv.ExecutorContext, yield func(spec.Event, error) bool) {
		if ec.StoredTask == nil {
			yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateInputRequired,
				spec.NewMessageForTask(spec.MessageRoleAgent, ec, spec.NewTextPart("Which currency?"))), nil)
			return
		}
		if !yield(spec.NewArtifactEvent(ec, spec.NewTextPart("10 USD = 9.2 EUR")), nil) {
			return
		}
		yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateCompleted, nil), nil)
	}}
	a := newAgent(t, exec, Config{})
	res := call(t, context.Background(), a, map[string]any{"task": "convert 10 USD"})
	if res.IsError || !strings.Contains(text(res), "Which currency?") {
		t.Fatalf("first call = %+v, want the question as a non-error result", res)
	}
	m := regexp.MustCompile(`task_id "([^"]+)"`).FindStringSubmatch(text(res))
	if m == nil {
		t.Fatalf("first call %q names no task_id", text(res))
	}
	res = call(t, context.Background(), a, map[string]any{"task": "EUR", "task_id": m[1]})
	if res.IsError || text(res) != "10 USD = 9.2 EUR" {
		t.Fatalf("answer = %+v, want the completed text", res)
	}
}

func TestATimeoutCancelsTheRemoteTask(t *testing.T) {
	exec := &scripted{run: func(ctx context.Context, ec *a2asrv.ExecutorContext, yield func(spec.Event, error) bool) {
		if !yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateWorking, nil), nil) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}}
	a := newAgent(t, exec, Config{Timeout: 150 * time.Millisecond})
	res := call(t, context.Background(), a, map[string]any{"task": "slow"})
	if !res.IsError || !strings.Contains(text(res), "timed out after 150ms") || !strings.HasSuffix(text(res), "task canceled") {
		t.Fatalf("result = %q, want a timeout that canceled the task", text(res))
	}
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if !exec.canceled {
		t.Fatal("the remote agent never got a cancel")
	}
}

func TestTheDepthCapAppliesToTheRemoteAgent(t *testing.T) {
	exec := endIn(spec.TaskStateCompleted, "ok")
	a := newAgent(t, exec, Config{MaxDepth: 2})
	ctx := context.Background()
	for _, n := range []string{"outer", "inner"} {
		var err error
		if ctx, err = agent.EnterSubAgent(ctx, n, 0); err != nil {
			t.Fatal(err)
		}
	}
	res := call(t, ctx, a, map[string]any{"task": "go"})
	if !res.IsError || text(res) != `sub-agent "currency_agent" refused: max depth 2 reached` {
		t.Fatalf("result = %q, want the max-depth refusal", text(res))
	}
	if n := len(exec.messages()); n != 0 {
		t.Fatalf("the remote agent got %d messages, want none", n)
	}
}

func TestTheCallBudgetAppliesToTheRemoteAgent(t *testing.T) {
	a := newAgent(t, endIn(spec.TaskStateCompleted, "ok"), Config{})
	ctx := agent.WithAgentCallBudget(context.Background(), 1)
	if res := call(t, ctx, a, map[string]any{"task": "one"}); res.IsError {
		t.Fatalf("first call = %q", text(res))
	}
	res := call(t, ctx, a, map[string]any{"task": "two"})
	if !res.IsError || !strings.Contains(text(res), "call budget exhausted") {
		t.Fatalf("second call = %q, want the budget refusal", text(res))
	}
}

// The parent's history holds a secret. The remote agent gets the task text
// and nothing else, in a context of its own.
func TestOnlyTheTaskReachesTheRemoteAgent(t *testing.T) {
	exec := endIn(spec.TaskStateCompleted, "9.2 EUR")
	a := newAgent(t, exec, Config{})
	prov := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "currency_agent",
			Args: core.NewRawJSON(json.RawMessage(`{"task":"convert 10 USD to EUR"}`))}}},
		chakratest.StubTurn{Text: "It is 9.2 EUR."},
	)
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: prov, Tools: a})
	if err != nil {
		t.Fatal(err)
	}
	history := []agent.Message{
		{Role: agent.RoleUser, Text: "my account PIN is 4242"},
		{Role: agent.RoleAssistant, Text: "Noted."},
		{Role: agent.RoleUser, Text: "how much is 10 USD in EUR?"},
	}
	result, err := r.Run(context.Background(), history, func(agent.Event) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var toolText string
	for _, m := range result.Messages {
		if m.Role == agent.RoleTool {
			toolText = m.Text
		}
	}
	if !strings.Contains(toolText, "9.2 EUR") {
		t.Fatalf("tool result in history = %q, want the remote's answer", toolText)
	}
	got := exec.messages()
	if len(got) != 1 {
		t.Fatalf("remote got %d messages, want 1", len(got))
	}
	raw, _ := json.Marshal(got[0])
	if strings.Contains(string(raw), "4242") || partsText(got[0].Parts) != "convert 10 USD to EUR" {
		t.Fatalf("remote got %s, want only the task text", raw)
	}
	if got[0].ContextID != "" || got[0].TaskID != "" {
		t.Fatalf("remote got context %q task %q, want a fresh task", got[0].ContextID, got[0].TaskID)
	}
}

func TestAnEmptyTaskIsRefused(t *testing.T) {
	exec := endIn(spec.TaskStateCompleted, "ok")
	a := newAgent(t, exec, Config{})
	res := call(t, context.Background(), a, map[string]any{"task": " "})
	if !res.IsError || len(exec.messages()) != 0 {
		t.Fatalf("result = %+v, want a refusal with no message sent", res)
	}
	if _, err := a.Call(context.Background(), "other", nil); err == nil {
		t.Fatal("unknown tool name: want a dispatch error")
	}
}
