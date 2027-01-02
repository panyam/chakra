package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/panyam/mcpkit/core"
)

// deskStep runs one step of calls through a gate, and then a closing reply.
// Tools whose name starts with "get" are read-only.
type deskStep struct {
	gate ToolMiddleware
	// before goes ahead of the gate.
	before []ToolMiddleware
	// run is called inside each tool, when set.
	run func(ctx context.Context, name string)

	mu    sync.Mutex
	asked []string
	ran   []string
}

func (d *deskStep) ask(answer func(name string) bool) AskFunc {
	return func(_ context.Context, info ToolCallInfo) (bool, error) {
		d.mu.Lock()
		d.asked = append(d.asked, info.Call.Name)
		d.mu.Unlock()
		return answer(info.Call.Name), nil
	}
}

func (d *deskStep) Tools(context.Context) ([]core.ToolDef, error) {
	var defs []core.ToolDef
	for _, n := range []string{"refund", "email", "close", "note", "get"} {
		def := core.ToolDef{Name: n}
		if n == "get" {
			def.Annotations = map[string]any{"readOnlyHint": true}
		}
		defs = append(defs, def)
	}
	return defs, nil
}

func (d *deskStep) Call(ctx context.Context, name string, _ map[string]any) (*core.ToolResult, error) {
	if d.run != nil {
		d.run(ctx, name)
	}
	d.mu.Lock()
	d.ran = append(d.ran, name)
	d.mu.Unlock()
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: name + " done"}}}, nil
}

// send has the model send calls in one step, and returns what it read back
// for each, by tool name.
func (d *deskStep) send(t *testing.T, calls ...string) map[string]string {
	t.Helper()
	var tcs []ToolCall
	for i, n := range calls {
		tcs = append(tcs, ToolCall{ID: fmt.Sprint(i), Name: n, Args: core.NewRawJSON([]byte(`{}`))})
	}
	p := NewStubProvider(StubTurn{ToolCalls: tcs}, StubTurn{Text: "ok"}, StubTurn{Text: "ok, without the held calls"})
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: d, ToolMiddleware: append(slices.Clip(d.before), d.gate)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := r.Run(ctx, []Message{{Role: RoleUser, Text: "go"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]string{}
	for _, m := range res.Messages {
		if m.Role == RoleTool {
			read[calls[slices.IndexFunc(tcs, func(c ToolCall) bool { return c.ID == m.ToolCallID })]] = m.Text
		}
	}
	return read
}

// late delays the named call on its way to the gate.
func late(name string, by time.Duration) ToolMiddleware {
	return func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		if info.Call.Name == name {
			time.Sleep(by)
		}
		return next(ctx, info)
	}
}

func yes(string) bool { return true }

func TestQuestionsComeInTheModelsOrder(t *testing.T) {
	d := &deskStep{before: []ToolMiddleware{late("refund", 30*time.Millisecond)}}
	d.gate = NewTieredApproval(WithAsk(d.ask(yes))).WrapToolCall
	d.send(t, "refund", "email", "close")
	if got := strings.Join(d.asked, " "); got != "refund email close" {
		t.Errorf("asked about %s, want the order the model sent", got)
	}
}

func TestAPolicysQuestionsComeInTheModelsOrder(t *testing.T) {
	d := &deskStep{before: []ToolMiddleware{late("refund", 30*time.Millisecond)}}
	d.gate = newGate(t, PolicyGateConfig{
		Decider: PolicyDeciderFunc(func(context.Context, PolicyRequest) (PolicyDecision, error) {
			return PolicyDecision{Ask: true}, nil
		}),
		Approval: NewTieredApproval(WithAsk(d.ask(yes))),
	}).WrapToolCall
	d.send(t, "refund", "email", "close")
	if got := strings.Join(d.asked, " "); got != "refund email close" {
		t.Errorf("asked about %s, want the order the model sent", got)
	}
}

// The first call's refusal before the gate leaves no question to wait for.
func TestACallRefusedBeforeTheGateHoldsUpNobody(t *testing.T) {
	refuse := func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		if info.Call.Name == "refund" {
			return nil, DenyTool("not loaded")
		}
		return next(ctx, info)
	}
	d := &deskStep{before: []ToolMiddleware{refuse}}
	d.gate = NewTieredApproval(WithAsk(d.ask(yes))).WrapToolCall
	start := time.Now()
	d.send(t, "refund", "email")
	if got := strings.Join(d.ran, " "); got != "email" || time.Since(start) > arrivalGrace/2 {
		t.Errorf("ran %q after %v, want the email at once", got, time.Since(start))
	}
}

// One call at a time gets through this middleware, and it may be a later one.
// The step has to end anyway.
func TestAMiddlewareThatLetsOneCallThroughDoesNotHangTheStep(t *testing.T) {
	defer func(was time.Duration) { arrivalGrace = was }(arrivalGrace)
	arrivalGrace = 20 * time.Millisecond
	var one sync.Mutex
	d := &deskStep{before: []ToolMiddleware{
		late("refund", 30*time.Millisecond),
		func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
			one.Lock()
			defer one.Unlock()
			return next(ctx, info)
		},
	}}
	d.gate = NewTieredApproval(WithAsk(d.ask(yes))).WrapToolCall
	d.send(t, "refund", "email", "close")
	if len(d.ran) != 3 {
		t.Errorf("ran %v, want all three", d.ran)
	}
}

func noTo(tool string) func(string) bool { return func(name string) bool { return name != tool } }

func TestADeclineHoldsTheStepsOtherWrites(t *testing.T) {
	for _, tc := range []struct {
		name       string
		send       []string
		opts       []TieredOption
		asked, ran string
		held       []string
	}{
		{name: "a question that comes later isn't asked", send: []string{"refund", "email"},
			asked: "refund", held: []string{"email"}},
		{name: "a write that needs no question doesn't run", send: []string{"close", "refund"},
			opts: []TieredOption{WithToolRule("close", RuleAllow)}, asked: "refund", held: []string{"close"}},
		{name: "a call the user approved runs", send: []string{"note", "refund", "email"},
			asked: "note refund", ran: "note", held: []string{"email"}},
		{name: "a read runs", send: []string{"refund", "get"},
			opts: []TieredOption{WithToolRule("get", RuleAllow)}, asked: "refund", ran: "get"},
		{name: "a read that needs a question still gets it", send: []string{"refund", "get"},
			asked: "refund get", ran: "get"},
		{name: "a rule's refusal holds nothing", send: []string{"refund", "email"},
			opts: []TieredOption{WithToolRule("refund", RuleDeny)}, asked: "email", ran: "email"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &deskStep{}
			d.gate = NewTieredApproval(append(tc.opts, WithAsk(d.ask(noTo("refund"))))...).WrapToolCall
			read := d.send(t, tc.send...)
			if got := strings.Join(d.asked, " "); got != tc.asked {
				t.Errorf("asked about %q, want %q", got, tc.asked)
			}
			if got := strings.Join(d.ran, " "); got != tc.ran {
				t.Errorf("ran %q, want %q", got, tc.ran)
			}
			for _, h := range tc.held {
				if !strings.HasPrefix(read[h], toolDeniedPrefix+"held, since the user declined another call of this step: refund {}.") || !strings.Contains(read[h], "Send this call again") {
					t.Errorf("the model read %q for %s, want why it was held", read[h], h)
				}
			}
		})
	}
}

// A no reaches the gate by three ways, and each one holds the step.
func TestEveryKindOfDeclineHoldsTheStep(t *testing.T) {
	d := &deskStep{}
	chooser := WithChooser(func(_ context.Context, info ToolCallInfo) (Choice, error) {
		return Choice{Claimed: info.Call.Name == "refund"}, nil
	})
	policy := func(opts ...TieredOption) ToolMiddleware {
		return newGate(t, PolicyGateConfig{
			Decider: PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
				ask := req.Call.Call.Name == "refund"
				return PolicyDecision{Ask: ask, Allow: !ask}, nil
			}),
			Approval: NewTieredApproval(append(opts, WithDefaultMode(ModeAlwaysAllow))...),
		}).WrapToolCall
	}
	for name, gate := range map[string]ToolMiddleware{
		"part of a call":    NewTieredApproval(chooser, WithAsk(d.ask(yes))).WrapToolCall,
		"a policy's ask":    policy(WithPolicyAsk(func(context.Context, ToolCallInfo) (AskAnswer, error) { return AskDeclined, nil })),
		"a policy, plainly": policy(WithAsk(d.ask(noTo("refund")))),
	} {
		t.Run(name, func(t *testing.T) {
			d.gate, d.ran = gate, nil
			if d.send(t, "refund", "email"); len(d.ran) != 0 {
				t.Errorf("ran %v after the no", d.ran)
			}
		})
	}
}

func TestTheNextStepStartsClean(t *testing.T) {
	d := &deskStep{}
	gate := NewTieredApproval(WithAsk(d.ask(noTo("refund"))))
	d.gate = gate.WrapToolCall
	d.send(t, "refund", "email")
	d.send(t, "email")
	if got := strings.Join(d.ran, " "); got != "email" {
		t.Errorf("ran %q, want the email once it was sent again", got)
	}
}

// A read has to run while the user is still thinking about the write.
func TestAReadDoesNotWaitForAnAnswer(t *testing.T) {
	read := make(chan struct{})
	d := &deskStep{run: func(_ context.Context, name string) {
		if name == "get" {
			close(read)
		}
	}}
	d.gate = NewTieredApproval(WithToolRule("get", RuleAllow), WithAsk(func(ctx context.Context, _ ToolCallInfo) (bool, error) {
		select {
		case <-read:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	})).WrapToolCall
	d.send(t, "refund", "get")
	if len(d.ran) != 2 {
		t.Errorf("ran %v, want both", d.ran)
	}
}

// Say the call is a sub-agent. Its own step has its own questions, and they
// can't wait for the parent's.
func TestACallsOwnStepHasItsOwnQuestions(t *testing.T) {
	child := &deskStep{}
	child.gate = NewTieredApproval(WithAsk(child.ask(noTo("refund")))).WrapToolCall
	parent := &deskStep{run: func(ctx context.Context, name string) {
		if name == "note" {
			p := NewStubProvider(StubTurn{ToolCalls: []ToolCall{{ID: "a", Name: "refund"}, {ID: "b", Name: "email"}}}, StubTurn{Text: "ok"}, StubTurn{Text: "ok, without the email"})
			r, err := NewRunner(RunnerConfig{Provider: p, Tools: child, ToolMiddleware: []ToolMiddleware{child.gate}})
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := r.Run(ctx, []Message{{Role: RoleUser, Text: "go"}}, nil); err != nil {
				t.Error(err)
			}
		}
	}}
	parent.gate = NewTieredApproval(WithAsk(parent.ask(yes))).WrapToolCall
	parent.send(t, "note", "email")
	slices.Sort(parent.ran)
	if len(child.ran) != 0 || strings.Join(parent.ran, " ") != "email note" {
		t.Errorf("the child ran %v and the parent %v, want nothing and both", child.ran, parent.ran)
	}
}

// The user stops the turn while a question is open. The calls that wait on
// its answer have to end too.
func TestStoppingTheTurnEndsTheWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &deskStep{}
	d.gate = NewTieredApproval(WithToolRule("close", RuleAllow), WithAsk(func(ctx context.Context, _ ToolCallInfo) (bool, error) {
		cancel()
		<-ctx.Done()
		return false, ctx.Err()
	})).WrapToolCall
	p := NewStubProvider(StubTurn{ToolCalls: []ToolCall{{ID: "a", Name: "refund"}, {ID: "b", Name: "email"}, {ID: "c", Name: "close"}}})
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: d, ToolMiddleware: []ToolMiddleware{d.gate}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.Run(ctx, []Message{{Role: RoleUser, Text: "go"}}, nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn is still waiting")
	}
	if len(d.ran) != 0 {
		t.Errorf("ran %v after the stop", d.ran)
	}
}

// The user can cancel one call while its question is open. The rest of the
// turn goes on, so this has to hold the step as a no does.
func TestCancellingTheAskedCallHoldsTheStep(t *testing.T) {
	d := &deskStep{before: []ToolMiddleware{func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		if info.Call.Name == "refund" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 10*time.Millisecond)
			defer cancel()
		}
		return next(ctx, info)
	}}}
	d.gate = NewTieredApproval(WithToolRule("email", RuleAllow), WithAsk(func(ctx context.Context, _ ToolCallInfo) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	})).WrapToolCall
	if d.send(t, "refund", "email"); len(d.ran) != 0 {
		t.Errorf("ran %v after the cancel", d.ran)
	}
}

// Two calls of a step can use one tool, so the model has to read which of
// them the user declined.
func TestAHeldCallNamesTheDeclinedOne(t *testing.T) {
	s := newStepAsks(2)
	ctx := withStepAsk(context.Background(), s, 0)
	refund := func(args string) ToolCallInfo {
		return ToolCallInfo{Call: ToolCall{Name: "refund", Args: core.NewRawJSON([]byte(args))}}
	}
	stepAskFrom(ctx).answered(ctx, refund(`{"ticket":"T122"}`), false, nil)
	var d *ToolDeniedError
	if err := s.held(refund(`{"ticket":"T121"}`)); !errors.As(err, &d) || !strings.Contains(d.ModelReason, "T122") || strings.Contains(d.Reason, "T122") {
		t.Errorf("held with %+v, want the model told of T122", d)
	}
	long := core.NewRawJSON([]byte(`{"text":"` + strings.Repeat("é", 500) + `"}`))
	if got := briefArgs(long); len(got) > 210 || !utf8.ValidString(got) {
		t.Errorf("long arguments came out as %d bytes: %q", len(got), got)
	}
}
