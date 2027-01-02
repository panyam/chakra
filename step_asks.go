package agent

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/panyam/mcpkit/core"
)

// arrivalGrace is how long a call at the gate waits for a sibling that hasn't
// got there. Imagine a middleware that lets two calls through at a time. The
// third can't reach the gate until one of the two finishes, so waiting for it
// without a limit would hang the step. A test shortens it.
var arrivalGrace = 10 * time.Second

// askState is how far one call of a step has got with the permission gate.
type askState int

const (
	// askPending is a call that hasn't reached the gate.
	askPending askState = iota
	// askWaiting is a call that needs an answer and doesn't have it yet.
	askWaiting
	// askSettled is a call with nothing left to ask. It was answered, it
	// needed no answer, or it ended before the gate.
	askSettled
)

// stepAsks puts one step's approval questions in the model's order, and holds
// the rest of the step once the user declines a call (#777). The calls of a
// step run in parallel, and each finds its place here through its ctx.
type stepAsks struct {
	mu     sync.Mutex
	states []askState
	// declined is the first call the user said no to, and nil before one.
	declined *ToolCall
	// left collects what was held, for the end of the turn.
	left *heldCalls
	// changed is closed and replaced on every change.
	changed chan struct{}
}

func newStepAsks(calls int) *stepAsks {
	return &stepAsks{states: make([]askState, calls), changed: make(chan struct{})}
}

func (s *stepAsks) set(i int, to askState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states[i] == askSettled {
		return
	}
	s.states[i] = to
	close(s.changed)
	s.changed = make(chan struct{})
}

// wait returns once the first n calls are settled, leaving out call self. It
// waits for an answer as long as the user takes. It gives a call that hasn't
// reached the gate arrivalGrace.
func (s *stepAsks) wait(ctx context.Context, n, self int) error {
	for {
		s.mu.Lock()
		pending, waiting := false, false
		for i, st := range s.states[:n] {
			if i != self {
				pending = pending || st == askPending
				waiting = waiting || st == askWaiting
			}
		}
		changed := s.changed
		s.mu.Unlock()
		if !pending && !waiting {
			// A stopped turn closes its open question, which settles that
			// call. Without this check the calls behind it would run.
			return ctx.Err()
		}
		var late <-chan time.Time
		if !waiting {
			t := time.NewTimer(arrivalGrace)
			defer t.Stop()
			late = t.C
		}
		select {
		case <-changed:
		case <-late:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// stepAsk is one call's place in its step. A nil one, for a gate called
// outside a Runner, never waits.
type stepAsk struct {
	step *stepAsks
	i    int
}

type stepAskKey struct{}

func withStepAsk(ctx context.Context, s *stepAsks, i int) context.Context {
	return context.WithValue(ctx, stepAskKey{}, &stepAsk{step: s, i: i})
}

func stepAskFrom(ctx context.Context) *stepAsk {
	a, _ := ctx.Value(stepAskKey{}).(*stepAsk)
	return a
}

// begin waits until every earlier call of the step is settled, so the user
// gets this question after theirs. An error means this call isn't to be asked
// about. The caller calls answered with what came back.
func (a *stepAsk) begin(ctx context.Context, info ToolCallInfo) error {
	if a == nil {
		return nil
	}
	a.step.set(a.i, askWaiting)
	if err := a.step.wait(ctx, a.i, a.i); err != nil {
		return err
	}
	return a.step.held(info)
}

// pass is for a call that needs no question. A read goes ahead. A write waits
// for the whole step's answers, since the model may have sent it on the
// assumption that the others would run. An error means the call is held.
func (a *stepAsk) pass(ctx context.Context, info ToolCallInfo) error {
	if a == nil {
		return nil
	}
	a.settle()
	if info.ReadOnly {
		return nil
	}
	if err := a.step.wait(ctx, len(a.step.states), a.i); err != nil {
		return err
	}
	return a.step.held(info)
}

// answered records what came of the question, and lets the calls behind it go
// on. A user who cancels the call while its question is open has said no to it
// as well. A surface that failed to ask hasn't.
func (a *stepAsk) answered(ctx context.Context, info ToolCallInfo, yes bool, err error) {
	if a == nil {
		return
	}
	if !yes && (err == nil || ctx.Err() != nil) {
		a.step.mu.Lock()
		if a.step.declined == nil {
			a.step.declined = &info.Call
		}
		a.step.mu.Unlock()
	}
	a.settle()
}

func (a *stepAsk) settle() {
	if a != nil {
		a.step.set(a.i, askSettled)
	}
}

// held is the denial for a write in a step where the user declined another
// call, and nil in any other step. A read changes nothing, so it isn't held.
//
// The model reads the declined call's arguments too. Say a step has three
// refunds and the user declines the second. Told only that refund_order was
// declined, gemini-3.5-flash-lite dropped the third refund in 4 of 9 runs, and
// asked for the second one again in 5. Told which one, it dropped the third in
// 3 of 18, and asked again in 1.
func (s *stepAsks) held(info ToolCallInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.declined == nil || info.ReadOnly {
		return nil
	}
	s.left.add(info.Call, *s.declined)
	reason := "held, since the user declined " + s.declined.Name + " in the same step"
	call := s.declined.Name + " " + briefArgs(s.declined.Args)
	return &ToolDeniedError{
		Reason: reason,
		ModelReason: "held, since the user declined another call of this step: " + call +
			". They said no to that call only, so don't send it again. This " + info.Call.Name +
			" call did not run, and the user wasn't asked about it. The user's own request still stands, so finish the rest of it. " +
			"Send this call again now, unless it says or assumes that the declined call ran.",
	}
}

// briefArgs is a call's arguments, cut to a length that still tells one call
// from another. A file write has its whole text in them.
func briefArgs(args core.RawJSON) string {
	const most = 200
	s := string(args.Raw())
	if len(s) <= most {
		return s
	}
	return strings.ToValidUTF8(s[:most], "") + "..."
}
