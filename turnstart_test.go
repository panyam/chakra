package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// A TurnStart hook runs once per turn. Every model call of the turn shows
// its messages, and the turn's record leaves them out, so a next turn
// doesn't carry a stale recall (#408).
func TestTurnStartMessagesReachEveryStepAndStayOutOfTheRecord(t *testing.T) {
	src := NewFuncSource()
	if err := AddFunc(src, "noop", "does nothing", func(context.Context, struct{}) (string, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	p := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "1", Name: "noop", Args: core.NewRawJSON([]byte(`{}`))}}},
		StubTurn{Text: "done"},
	)
	runs := 0
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: src, MaxSteps: 4, TurnStart: []TurnStartHook{{
		Name: "recall",
		Run: func(_ context.Context, info TurnStartInfo) ([]Message, error) {
			runs++
			if len(info.History) != 1 || info.History[0].Text != "hi" {
				t.Errorf("History = %v, want the user's message", info.History)
			}
			return []Message{{Role: RoleSystem, Text: "recalled: the user likes tea"}}, nil
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Errorf("the hook ran %d times, want once per turn", runs)
	}
	reqs := p.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d model calls, want 2", len(reqs))
	}
	for i, req := range reqs {
		if req.Messages[0].Text != "recalled: the user likes tea" {
			t.Errorf("call %d starts with %q, want the recalled note first", i+1, req.Messages[0].Text)
		}
	}
	for _, m := range res.Messages {
		if strings.Contains(m.Text, "recalled") {
			t.Errorf("the record holds the turn-start note: %+v", m)
		}
	}
}

// Hooks run in order, and an error from one ends the turn before any model
// call.
func TestTurnStartHooksRunInOrderAndAnErrorEndsTheTurn(t *testing.T) {
	p := NewStubProvider(StubTurn{Text: "done"})
	note := func(text string) TurnStartHook {
		return TurnStartHook{Name: text, Run: func(context.Context, TurnStartInfo) ([]Message, error) {
			return []Message{{Role: RoleSystem, Text: text}}, nil
		}}
	}
	r, err := NewRunner(RunnerConfig{Provider: p, TurnStart: []TurnStartHook{note("first"), note("second")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	got := p.Requests()[0].Messages
	if got[0].Text != "first" || got[1].Text != "second" || got[2].Text != "hi" {
		t.Errorf("messages = %v, want first, second, then the user's", got)
	}

	boom := errors.New("store down")
	p = NewStubProvider(StubTurn{Text: "done"})
	r, err = NewRunner(RunnerConfig{Provider: p, TurnStart: []TurnStartHook{{Name: "recall", Run: func(context.Context, TurnStartInfo) ([]Message, error) {
		return nil, boom
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil); !errors.Is(err, boom) || !strings.Contains(err.Error(), `"recall"`) {
		t.Errorf("err = %v, want the hook's error naming it", err)
	}
	if n := len(p.Requests()); n != 0 {
		t.Errorf("%d model calls after a failed hook, want none", n)
	}
}

// A caller's request stage sees the turn-start messages, with or without a
// Selector, and the Selector sees the history without them.
func TestTurnStartMessagesReachRequestStagesAfterTheSelector(t *testing.T) {
	for _, withSelector := range []bool{false, true} {
		p := NewStubProvider(StubTurn{Text: "done"})
		var stageSaw, selectorSaw string
		cfg := RunnerConfig{Provider: p,
			TurnStart: []TurnStartHook{{Name: "recall", Run: func(context.Context, TurnStartInfo) ([]Message, error) {
				return []Message{{Role: RoleSystem, Text: "note"}}, nil
			}}},
			StepStages: []StepStage{{Name: "probe", Scope: ScopeRequest, Run: func(_ context.Context, _ StepInfo, v StepView) (StepView, error) {
				stageSaw = v.Messages[0].Text
				return v, nil
			}}},
		}
		if withSelector {
			cfg.Selector = func(_ context.Context, history []Message, tools []core.ToolDef) ([]core.ToolDef, error) {
				selectorSaw = history[0].Text
				return tools, nil
			}
		}
		r, err := NewRunner(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil); err != nil {
			t.Fatal(err)
		}
		if stageSaw != "note" {
			t.Errorf("selector=%v: the request stage saw %q first, want the turn-start note", withSelector, stageSaw)
		}
		if withSelector && selectorSaw != "hi" {
			t.Errorf("the selector saw %q first, want the user's message", selectorSaw)
		}
	}
}
