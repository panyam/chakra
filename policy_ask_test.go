package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// askOutside asks about anything the session wasn't given.
var askOutside = PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
	if out := req.NotGiven(); len(out) > 0 {
		return PolicyDecision{Ask: true, Policy: "ask-outside", Reason: out[0].String()}, nil
	}
	return PolicyDecision{Allow: true}, nil
})

// asker answers policy questions and counts them, and counts the plain asks
// a call gets as well.
type asker struct {
	answer        AskAnswer
	policy, plain int
	last          ToolCallInfo
}

func (a *asker) gate(t *testing.T, reach ReachFunc, opts ...TieredOption) *PolicyGate {
	t.Helper()
	opts = append([]TieredOption{
		WithAsk(func(context.Context, ToolCallInfo) (bool, error) { a.plain++; return true, nil }),
		WithPolicyAsk(func(_ context.Context, info ToolCallInfo) (AskAnswer, error) {
			a.policy++
			a.last = info
			return a.answer, nil
		}),
	}, opts...)
	return newGate(t, PolicyGateConfig{Decider: askOutside, Reach: reach, Approval: NewTieredApproval(opts...)})
}

func callGate(t *testing.T, g *PolicyGate, info ToolCallInfo) (ran bool, err error) {
	t.Helper()
	_, err = g.WrapToolCall(context.Background(), info, func(ctx context.Context, _ ToolCallInfo) (*core.ToolResult, error) {
		ran = true
		return &core.ToolResult{}, nil
	})
	return ran, err
}

// One call gets one question, even when the mode would ask about it too.
func TestPolicyAskAsksOnce(t *testing.T) {
	a := &asker{answer: AskOnce}
	g := a.gate(t, reachesOf(zshrc), WithDefaultMode(ModeAlwaysAsk))
	ran, err := callGate(t, g, taintCall("read_file", true, false))
	if err != nil || !ran {
		t.Fatalf("ran %v, err %v, want the approved call to run", ran, err)
	}
	if a.policy != 1 || a.plain != 0 {
		t.Errorf("%d policy questions and %d plain ones, want one policy question", a.policy, a.plain)
	}
	if q := a.last.PolicyAsk; q == nil || q.Policy != "ask-outside" || !strings.Contains(q.Reason, "/home/u/.zshrc, outside this session") {
		t.Errorf("the question got %+v", q)
	}
}

func TestPolicyAskDeclinedDoesNotRun(t *testing.T) {
	a := &asker{answer: AskDeclined}
	g := a.gate(t, reachesOf(zshrc), WithDefaultMode(ModeAlwaysAllow))
	ran, err := callGate(t, g, taintCall("read_file", true, false))
	var denied *ToolDeniedError
	if ran || !errors.As(err, &denied) {
		t.Fatalf("ran %v, err %v, want a denial", ran, err)
	}
	if !strings.Contains(denied.ModelReason, "outside this session") {
		t.Errorf("the model was told %q, without why it was asked about", denied.ModelReason)
	}
	if n := g.Facts().Calls["read_file"]; n != 0 {
		t.Errorf("a declined call counted %d times", n)
	}
}

// "This call" covers one call. "The rest of the session" covers the same
// thing until the session changes, and nothing else.
func TestPolicyAskScope(t *testing.T) {
	a := &asker{answer: AskOnce}
	reach := zshrc
	g := a.gate(t, func(context.Context, ToolCallInfo) []Reach { return []Reach{reach} }, WithDefaultMode(ModeAlwaysAllow))
	call := func(want int, why string) {
		t.Helper()
		if ran, err := callGate(t, g, taintCall("read_file", true, false)); !ran || err != nil {
			t.Fatalf("%s: ran %v, err %v", why, ran, err)
		}
		if a.policy != want {
			t.Fatalf("%s: %d questions so far, want %d", why, a.policy, want)
		}
	}
	call(1, "first read")
	call(2, "a second read after approving one call")
	a.answer = AskSession
	call(3, "a third read")
	call(3, "a read after approving the session")
	reach.ID = "/home/u/.netrc"
	call(4, "another file")
	reach = zshrc
	reach.Action = "rm"
	call(5, "another action on the approved file")
	reach = zshrc
	g.Reset()
	call(6, "a new session")
}

// The mode still applies to a call the user approved earlier for the session.
func TestPolicyAskSessionApprovalLeavesTheModeInForce(t *testing.T) {
	a := &asker{answer: AskSession}
	g := a.gate(t, reachesOf(zshrc), WithDefaultMode(ModeAlwaysAsk))
	for range 2 {
		if _, err := callGate(t, g, taintCall("shell", false, true)); err != nil {
			t.Fatal(err)
		}
	}
	if a.policy != 1 || a.plain != 1 {
		t.Errorf("%d policy questions and %d plain ones, want one each", a.policy, a.plain)
	}
}

// A call the tool can't tell about is approved by its exact arguments.
func TestPolicyAskSessionApprovalOfAnUnknownCall(t *testing.T) {
	a := &asker{answer: AskSession}
	g := a.gate(t, reachesOf(Reach{Where: ReachUnknown, Note: "a script"}), WithDefaultMode(ModeAlwaysAllow))
	run := func(script string) {
		t.Helper()
		info := taintCall("shell", false, true)
		info.Call.Args = mustRaw(t, map[string]string{"cmd": script})
		if _, err := callGate(t, g, info); err != nil {
			t.Fatal(err)
		}
	}
	run("one")
	run("one")
	run("two")
	if a.policy != 2 {
		t.Errorf("%d questions for two scripts, want 2", a.policy)
	}
}

func TestPolicyAskNeverOverridesARefusal(t *testing.T) {
	for name, opt := range map[string]TieredOption{
		"a deny rule": WithToolRule("read_file", RuleDeny),
		"a forbidden verdict": WithClassifier(func(context.Context, ToolCallInfo) (CallClass, bool) {
			return CallClass{Disposition: DispositionForbidden}, true
		}),
	} {
		t.Run(name, func(t *testing.T) {
			a := &asker{answer: AskOnce}
			ran, err := callGate(t, a.gate(t, reachesOf(zshrc), opt), taintCall("read_file", true, false))
			if ran || err == nil || a.policy != 0 {
				t.Errorf("ran %v, err %v, %d questions; want a refusal and no question", ran, err, a.policy)
			}
		})
	}
}

// With nobody to ask, a policy's ask refuses the call.
func TestPolicyAskFailsClosed(t *testing.T) {
	for name, approval := range map[string]*TieredApproval{
		"no permission gate":        nil,
		"a permission gate, no ask": NewTieredApproval(WithDefaultMode(ModeAlwaysAllow)),
	} {
		t.Run(name, func(t *testing.T) {
			g := newGate(t, PolicyGateConfig{Decider: askOutside, Reach: reachesOf(zshrc), Approval: approval})
			ran, err := callGate(t, g, taintCall("read_file", true, false))
			var denied *ToolDeniedError
			if ran || !errors.As(err, &denied) {
				t.Errorf("ran %v, err %v, want a denial", ran, err)
			}
		})
	}
}

// A surface with a yes/no prompt only still answers for one call.
func TestPolicyAskFallsBackToThePlainAsk(t *testing.T) {
	asked := 0
	g := newGate(t, PolicyGateConfig{Decider: askOutside, Reach: reachesOf(zshrc), Approval: NewTieredApproval(
		WithDefaultMode(ModeAlwaysAllow), WithRememberApprovals(true),
		WithAsk(func(context.Context, ToolCallInfo) (bool, error) { asked++; return true, nil }))})
	for range 2 {
		if ran, err := callGate(t, g, taintCall("read_file", true, false)); !ran || err != nil {
			t.Fatalf("ran %v, err %v", ran, err)
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times, want 2", asked)
	}
}

func mustRaw(t *testing.T, v any) core.RawJSON {
	t.Helper()
	raw, err := core.MarshalRawJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
