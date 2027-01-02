package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/panyam/mcpkit/core"
)

// cutBy is a reply that broke off because of cause.
func cutBy(cause error) error { return fmt.Errorf("%w: %w", ErrReplyCut, cause) }

func quickCut(t *testing.T, wait time.Duration) {
	t.Helper()
	saved := cutWait
	cutWait = wait
	t.Cleanup(func() { cutWait = saved })
}

func TestACutReplyIsAskedAgainInTheSameStep(t *testing.T) {
	quickCut(t, time.Millisecond)
	ran := 0
	tools := NewFuncSource()
	AddFunc(tools, "look", "looks", func(context.Context, struct{}) (string, error) { ran++; return "seen", nil })
	half := StubTurn{Deltas: []Delta{{Kind: DeltaText, Text: "The ans"}, {Kind: DeltaToolCallStart, ToolCallID: "x", ToolName: "look"}}}
	p := &goingSilent{err: cutBy(io.ErrUnexpectedEOF), at: map[int]bool{2: true}, StubProvider: NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "look", Args: core.NewRawJSON([]byte(`{}`))}}}, half, streamed("The answer"))}
	res, events, err := runSilent(t, RunnerConfig{Provider: p, Tools: tools}, core.RawJSON{})
	if err != nil || res.Text != "The answer" || res.Steps != 2 {
		t.Fatalf("%+v %v, want the answer in two steps", res, err)
	}
	if ran != 1 {
		t.Errorf("the tool ran %d times, want once: the cut reply's call never completed", ran)
	}
	if reqs := p.Requests(); len(reqs) != 3 || len(reqs[2].Messages) != 3 {
		t.Errorf("the retry must have the earlier step in it: %+v", reqs)
	}
	w := kindsOf(events, EventTextWithdrawn)
	if len(w) != 1 || w[0].Step != 2 || w[0].Reason != "agent: the reply was cut off: unexpected EOF, so it is asked again" {
		t.Errorf("withdrew %+v", w)
	}
}

// twoErrors fails its first call with one error and the next with another.
type twoErrors struct {
	*goingSilent
	second error
}

func (p *twoErrors) Stream(ctx context.Context, req ProviderRequest) (Stream, error) {
	if p.calls == 1 {
		p.err = p.second
	}
	return p.goingSilent.Stream(ctx, req)
}

func TestTheSecondFailureFailsTheTurn(t *testing.T) {
	quickCut(t, time.Millisecond)
	reset := errors.New("connection reset by peer")
	for name, c := range map[string]struct{ first, second error }{
		"cut twice":            {cutBy(io.ErrUnexpectedEOF), cutBy(reset)},
		"silent and then cut":  {silent, cutBy(reset)},
		"cut and then refused": {cutBy(io.ErrUnexpectedEOF), reset},
	} {
		t.Run(name, func(t *testing.T) {
			p := &twoErrors{second: c.second, goingSilent: &goingSilent{err: c.first, at: map[int]bool{1: true, 2: true},
				StubProvider: NewStubProvider(streamed("a"), streamed("b"), streamed("c"))}}
			_, events, err := runSilent(t, RunnerConfig{Provider: p}, core.RawJSON{})
			if !errors.Is(err, reset) || p.calls != 2 {
				t.Errorf("%v after %d calls, want the second error after 2", err, p.calls)
			}
			if e := kindsOf(events, EventError); len(e) != 1 || !strings.Contains(e[0].Error, "reset by peer") {
				t.Errorf("error events %+v", e)
			}
		})
	}
}

func TestACancelEndsTheWaitBeforeTheRetry(t *testing.T) {
	quickCut(t, time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	p := &goingSilent{err: cutBy(io.ErrUnexpectedEOF), at: map[int]bool{1: true}, StubProvider: NewStubProvider(streamed("a"), streamed("b"))}
	r, err := NewRunner(RunnerConfig{Provider: p})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := r.Run(ctx, []Message{{Role: RoleUser, Text: "go"}}, func(Event) {}); err == nil || p.calls != 1 {
		t.Errorf("%v after %d calls, want an error after one", err, p.calls)
	}
}

func TestACutAfterASpokenSentenceFailsTheTurn(t *testing.T) {
	quickCut(t, time.Hour) // it must not wait either
	p := &goingSilent{err: cutBy(io.ErrUnexpectedEOF), at: map[int]bool{1: true}, StubProvider: NewStubProvider(streamed("Your flight is booked. ", "It lea"), streamed("x"))}
	_, _, err := runSilent(t, RunnerConfig{Provider: p, HoldReply: HoldSentence}, core.RawJSON{})
	if !errors.Is(err, ErrReplyCut) || p.calls != 1 {
		t.Errorf("%v after %d calls, want the turn to fail after one", err, p.calls)
	}
}

func TestACutFinalizeIsAskedAgain(t *testing.T) {
	quickCut(t, time.Millisecond)
	p := &goingSilent{err: cutBy(io.ErrUnexpectedEOF), at: map[int]bool{2: true}, StubProvider: NewStubProvider(streamed("42"), StubTurn{}, StubTurn{Text: `{"n":42}`})}
	res, _, err := runSilent(t, RunnerConfig{Provider: p}, core.NewRawJSON([]byte(`{"type":"object","required":["n"]}`)))
	if err != nil || string(res.Structured.Raw()) != `{"n":42}` {
		t.Errorf("%+v %v", res, err)
	}
}
