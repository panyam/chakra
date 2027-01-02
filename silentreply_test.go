package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

var silent = fmt.Errorf("%w for 2s", ErrReplySilent)

// goingSilent wraps a stub. The calls in at, counted from one, send their
// script's deltas and then fail, as a provider does when the server goes quiet.
type goingSilent struct {
	*StubProvider
	err   error
	at    map[int]bool
	calls int
}

func (g *goingSilent) Stream(ctx context.Context, req ProviderRequest) (Stream, error) {
	g.calls++
	s, err := g.StubProvider.Stream(ctx, req)
	if err != nil || !g.at[g.calls] {
		return s, err
	}
	return &cutStream{Stream: s, err: g.err}, nil
}

func (g *goingSilent) Generate(ctx context.Context, req ProviderRequest) (*ProviderResponse, error) {
	g.calls++
	resp, err := g.StubProvider.Generate(ctx, req)
	if g.at[g.calls] {
		return nil, g.err
	}
	return resp, err
}

type cutStream struct {
	Stream
	err error
}

func (c *cutStream) Recv() (Delta, error) {
	d, err := c.Stream.Recv()
	if errors.Is(err, io.EOF) || d.Kind == DeltaFinish {
		return Delta{}, c.err
	}
	return d, err
}

func runSilent(t *testing.T, cfg RunnerConfig, schema core.RawJSON) (*TurnResult, []Event, error) {
	t.Helper()
	r, err := NewRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	res, err := r.RunTurn(t.Context(), TurnRequest{TurnID: "t", History: []Message{{Role: RoleUser, Text: "go"}}, ResponseSchema: schema, Emit: func(e Event) { events = append(events, e) }})
	return res, events, err
}

func TestASilentReplyIsAskedAgainInTheSameStep(t *testing.T) {
	ran := 0
	tools := NewFuncSource()
	AddFunc(tools, "look", "looks", func(context.Context, struct{}) (string, error) { ran++; return "seen", nil })
	half := StubTurn{Deltas: []Delta{
		{Kind: DeltaReasoning, Text: "hmm"},
		{Kind: DeltaText, Text: "The ans"},
		{Kind: DeltaToolCallStart, ToolCallID: "x", ToolName: "look"},
	}}
	p := &goingSilent{err: silent, at: map[int]bool{2: true}, StubProvider: NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "look", Args: core.NewRawJSON([]byte(`{}`))}}}, half, streamed("The answer"))}
	res, events, err := runSilent(t, RunnerConfig{Provider: p, Tools: tools}, core.RawJSON{})
	if err != nil || res.Text != "The answer" || res.Steps != 2 {
		t.Fatalf("%+v %v, want the answer in two steps", res, err)
	}
	if ran != 1 {
		t.Errorf("the tool ran %d times, want once: the cut reply's call never completed", ran)
	}
	reqs := p.Requests()
	if len(reqs) != 3 || len(reqs[2].Messages) != 3 || len(reqs[1].Messages) != 3 {
		t.Errorf("the retry must send the same three messages, earlier step included: %+v", reqs)
	}
	w := kindsOf(events, EventTextWithdrawn)
	if len(w) != 1 || w[0].Text != "" || w[0].Step != 2 || w[0].Reason != "agent: the model sent nothing for 2s, so it is asked again" {
		t.Fatalf("withdrew %+v", w)
	}
	deltas := kindsOf(events, EventTextDelta)
	first, last := deltas[0], deltas[len(deltas)-1]
	if first.MessageID != w[0].MessageID || last.MessageID == w[0].MessageID || last.MessageID != res.Messages[len(res.Messages)-1].ID {
		t.Errorf("ids: cut reply %q, withdrawn %q, new reply %q", first.MessageID, w[0].MessageID, last.MessageID)
	}
	if b, e := len(kindsOf(events, EventThinkingBegin)), len(kindsOf(events, EventThinkingEnd)); b != e {
		t.Errorf("%d thinking-begin, %d thinking-end", b, e)
	}
	if n := len(kindsOf(events, EventStep)); n != 2 {
		t.Errorf("%d step events, want 2", n)
	}
}

func TestTwoSilentRepliesFailTheTurn(t *testing.T) {
	p := &goingSilent{err: silent, at: map[int]bool{1: true, 2: true}, StubProvider: NewStubProvider(streamed("a"), streamed("b"), streamed("c"))}
	_, events, err := runSilent(t, RunnerConfig{Provider: p}, core.RawJSON{})
	if !errors.Is(err, ErrReplySilent) || p.calls != 2 {
		t.Errorf("%v after %d calls, want ErrReplySilent after 2", err, p.calls)
	}
	if e := kindsOf(events, EventError); len(e) != 1 || !strings.Contains(e[0].Error, "sent nothing for 2s") {
		t.Errorf("error events %+v", e)
	}
}

func TestOtherStreamErrorsAreNotRetried(t *testing.T) {
	p := &goingSilent{err: errors.New("boom"), at: map[int]bool{1: true}, StubProvider: NewStubProvider(streamed("a"), streamed("b"))}
	if _, _, err := runSilent(t, RunnerConfig{Provider: p}, core.RawJSON{}); err == nil || p.calls != 1 {
		t.Errorf("%v after %d calls, want the error after one", err, p.calls)
	}
}

func TestASpokenSentenceIsNotSaidTwice(t *testing.T) {
	p := &goingSilent{err: silent, at: map[int]bool{1: true}, StubProvider: NewStubProvider(streamed("Your flight is booked. ", "It lea"), streamed("Your flight is booked."))}
	_, events, err := runSilent(t, RunnerConfig{Provider: p, HoldReply: HoldSentence}, core.RawJSON{})
	if !errors.Is(err, ErrReplySilent) || p.calls != 1 {
		t.Errorf("%v after %d calls, want the turn to fail after one", err, p.calls)
	}
	if got := shown(events); got != "Your flight is booked. " {
		t.Errorf("showed %q", got)
	}
}

func TestASilentFinalizeIsAskedAgain(t *testing.T) {
	p := &goingSilent{err: silent, at: map[int]bool{2: true}, StubProvider: NewStubProvider(streamed("42"), StubTurn{}, StubTurn{Text: `{"n":42}`})}
	res, _, err := runSilent(t, RunnerConfig{Provider: p}, core.NewRawJSON([]byte(`{"type":"object","required":["n"]}`)))
	if err != nil || string(res.Structured.Raw()) != `{"n":42}` {
		t.Errorf("%+v %v", res, err)
	}
}

func TestASilentSummaryIsAskedAgain(t *testing.T) {
	p := &goingSilent{err: silent, at: map[int]bool{1: true}, StubProvider: NewStubProvider(StubTurn{}, StubTurn{Text: "they asked for X"})}
	c, err := NewSummarizingCompactor(SummarizingConfig{Provider: p, MaxTokens: 5, KeepRecent: 1})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("word ", 50)
	got, err := c.Compact(t.Context(), []Message{{Role: RoleUser, Text: long}, {Role: RoleAssistant, Text: long}, {Role: RoleUser, Text: "next"}})
	if err != nil || p.calls != 2 || !strings.Contains(got[0].Text, "they asked for X") {
		t.Errorf("%+v %v after %d calls", got, err, p.calls)
	}
}
