package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
	p := NewStubProvider(StubTurn{ToolCalls: tcs}, StubTurn{Text: "ok"})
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
