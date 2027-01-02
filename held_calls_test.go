package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func heldTestCalls(calls ...string) StubTurn {
	var t StubTurn
	for i, c := range calls {
		name, args, _ := strings.Cut(c, " ")
		t.ToolCalls = append(t.ToolCalls, ToolCall{ID: fmt.Sprint(i, c), Name: name, Args: core.NewRawJSON([]byte(args))})
	}
	return t
}

// runWithANo plays the model's turns with a user who declines every refund. It
// returns the reminders, and what ran.
func runWithANo(t *testing.T, maxSteps int, hooks []TurnEndHook, turns ...StubTurn) (reminders []string, ran string, res *TurnResult) {
	t.Helper()
	d := &deskStep{}
	r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(turns...), Tools: d, MaxSteps: maxSteps, TurnEnd: hooks,
		ToolMiddleware: []ToolMiddleware{NewTieredApproval(WithAsk(d.ask(noTo("refund")))).WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	res, err = r.Run(context.Background(), []Message{{Role: RoleUser, Text: "go"}}, func(e Event) {
		if e.Kind == EventTurnContinued {
			reminders = append(reminders, e.Reason)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(d.ran)
	return reminders, strings.Join(d.ran, " "), res
}

func TestAForgottenHeldCallIsListedOnce(t *testing.T) {
	reminders, ran, res := runWithANo(t, 0, nil,
		heldTestCalls(`refund {"id":"T122"}`, `close {"id":"T119","to":"closed"}`, `close {"id":"T121","to":"closed"}`, `email {"id":"T121","body":"Hi"}`),
		heldTestCalls(`close {"id":"T121","to":"closed"}`, `email {"id":"T121","body":"Hello Tess"}`),
		StubTurn{Text: "Done."},
		heldTestCalls(`close {"id":"T119","to":"closed"}`),
		StubTurn{Text: "All done."})
	if len(reminders) != 1 {
		t.Fatalf("got %d reminders, want 1: %q", len(reminders), reminders)
	}
	if n := reminders[0]; !strings.Contains(n, `- close {"id":"T119","to":"closed"} (the user declined refund {"id":"T122"})`) || strings.Contains(n, "T121") {
		t.Errorf("the reminder has the wrong calls:\n%s", n)
	}
	if ran != "close close email" || res.Text != "All done." {
		t.Errorf("ran %q and answered %q, want both closes and the email", ran, res.Text)
	}
}

func TestNoReminderWithoutAForgottenCall(t *testing.T) {
	no := heldTestCalls(`refund {"id":"T122"}`, `email {"id":"T121"}`)
	for name, tc := range map[string]struct {
		maxSteps int
		turns    []StubTurn
	}{
		"nothing was declined": {turns: []StubTurn{heldTestCalls(`email {"id":"T121"}`), {Text: "ok"}}},
		"only the refund":      {turns: []StubTurn{heldTestCalls(`refund {"id":"T122"}`), {Text: "ok"}}},
		"it was sent again":    {turns: []StubTurn{no, heldTestCalls(`email {"id":"T121"}`), {Text: "ok"}}},
		"too few steps left":   {maxSteps: 3, turns: []StubTurn{no, {Text: "ok"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if reminders, _, _ := runWithANo(t, tc.maxSteps, nil, tc.turns...); len(reminders) != 0 {
				t.Errorf("got a reminder: %q", reminders)
			}
		})
	}
}

// A model that leaves the calls out on purpose answers again, and that ends
// the turn.
func TestTheModelMayLeaveAHeldCallOut(t *testing.T) {
	judged := 0
	hook := func(context.Context, TurnEndInfo) (TurnEndVerdict, error) { judged++; return TurnEndVerdict{}, nil }
	reminders, ran, res := runWithANo(t, 0, []TurnEndHook{hook},
		heldTestCalls(`refund {"id":"T122"}`, `email {"id":"T122"}`), StubTurn{Text: "Left Uma out."}, StubTurn{Text: "Left Uma out, as you said no."})
	if len(reminders) != 1 || ran != "" || res.Text != "Left Uma out, as you said no." {
		t.Errorf("got %d reminders, ran %q, answered %q", len(reminders), ran, res.Text)
	}
	if judged != 1 {
		t.Errorf("the turn-end hooks judged %d answers, want only the last", judged)
	}
}
