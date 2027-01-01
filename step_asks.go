package agent

import (
	"context"
	"sync"
	"time"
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

// stepAsks puts one step's approval questions in the model's order. The calls
// of a step run in parallel, and each finds its place here through its ctx.
type stepAsks struct {
	mu     sync.Mutex
	states []askState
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
			return nil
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
// gets this question after theirs. The caller calls settle once it has the
// answer.
func (a *stepAsk) begin(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.step.set(a.i, askWaiting)
	return a.step.wait(ctx, a.i, a.i)
}

func (a *stepAsk) settle() {
	if a != nil {
		a.step.set(a.i, askSettled)
	}
}
