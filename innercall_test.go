package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

var noArgs = core.NewRawJSON([]byte(`{}`))

// readFirst has each refund and each email read something before the gate.
func readFirst(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
	if !info.ReadOnly {
		if _, err := CallTool(ctx, "get", noArgs); err != nil {
			return nil, err
		}
	}
	return next(ctx, info)
}

// An inner call passes the same middleware as the model's calls and has events
// of its own. The model never reads its result.
func TestAnInnerCallIsSeenByTheChainAndNotTheModel(t *testing.T) {
	d := &deskStep{}
	d.run = func(ctx context.Context, name string) {
		if name != "refund" {
			return
		}
		res, err := CallTool(ctx, "get", noArgs)
		if err != nil || toolResultText(res) != "get done" {
			t.Errorf("the inner call gave %v, %v", res, err)
		}
	}
	var chain []string
	watch := func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		chain = append(chain, info.Call.ID+" "+info.Call.Name)
		if info.Call.Name == "get" && (!info.ReadOnly || info.NotOffered) {
			t.Errorf("the chain saw %+v", info)
		}
		return next(ctx, info)
	}
	p := NewStubProvider(StubTurn{ToolCalls: []ToolCall{{ID: "c4", Name: "refund", Args: noArgs}}}, StubTurn{Text: "ok"})
	// The model isn't offered get, as when tool search hasn't loaded it.
	only := func(_ context.Context, _ []Message, tools []core.ToolDef) ([]core.ToolDef, error) {
		return tools[:1], nil
	}
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: d, ToolMiddleware: []ToolMiddleware{watch}, Selector: only})
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	res, err := r.Run(t.Context(), []Message{{Role: RoleUser, Text: "go"}}, func(e Event) {
		if e.ToolCall != nil {
			events = append(events, e.ToolCall.ID+" "+string(e.Kind))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"c4 refund", "c4/1 get"}; !slices.Equal(chain, want) {
		t.Errorf("the chain saw %q, want %q", chain, want)
	}
	if want := []string{"c4 tool-begin", "c4/1 tool-begin", "c4/1 tool-end", "c4 tool-end"}; !slices.Equal(events, want) {
		t.Errorf("events %q, want %q", events, want)
	}
	for _, m := range res.Messages {
		if strings.Contains(m.Text, "get done") || m.ToolCallID == "c4/1" {
			t.Errorf("the history has the inner call: %+v", m)
		}
	}
}

// The gate lets a read through without a question. That must not count as the
// answer for the call that made the read, or the email would go out.
func TestAnInnerCallDoesNotAnswerForItsParent(t *testing.T) {
	d := &deskStep{before: []ToolMiddleware{readFirst}}
	d.gate = NewTieredApproval(WithDefaultMode(ModeReadOnlyAuto), WithAsk(d.ask(func(name string) bool { return name != "refund" }))).WrapToolCall
	read := d.send(t, "refund", "email")
	if !slices.Equal(d.asked, []string{"refund"}) {
		t.Errorf("asked about %q, want only the refund", d.asked)
	}
	if !strings.Contains(read["email"], "held") {
		t.Errorf("the email says %q, want held", read["email"])
	}
}

func TestInnerCallsThatAreRefused(t *testing.T) {
	d := &deskStep{}
	d.gate = func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		if info.Call.Name == "get" {
			return nil, DenyTool("not your ticket")
		}
		return next(ctx, info)
	}
	var kept context.Context
	d.run = func(ctx context.Context, _ string) {
		kept = ctx
		if _, err := CallTool(ctx, "email", noArgs); !errors.Is(err, ErrNotReadOnly) {
			t.Errorf("a write gave %v, want ErrNotReadOnly", err)
		}
		if _, err := CallTool(ctx, "nosuch", noArgs); !errors.Is(err, ErrUnknownTool) {
			t.Errorf("an unknown tool gave %v, want ErrUnknownTool", err)
		}
		if _, err := CallTool(ctx, "get", noArgs); err == nil || !strings.Contains(err.Error(), "not your ticket") {
			t.Errorf("a denied read gave %v, want the reason", err)
		}
	}
	d.send(t, "refund")
	if !slices.Equal(d.ran, []string{"refund"}) {
		t.Errorf("ran %q, want only the refund", d.ran)
	}
	for name, ctx := range map[string]context.Context{"after the call": kept, "outside a call": t.Context()} {
		if _, err := CallTool(ctx, "get", noArgs); !errors.Is(err, ErrNoToolCall) {
			t.Errorf("%s: %v, want ErrNoToolCall", name, err)
		}
	}
}
