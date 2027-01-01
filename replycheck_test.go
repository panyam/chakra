package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

const badNote = "Your last reply was stopped because it said BAD. Answer without it."

// noBad stops a reply once its text has "BAD" in it.
func noBad(v ReplyVerdict) ReplyCheck {
	return func(_ context.Context, r PartialReply) (ReplyVerdict, error) {
		if strings.Contains(r.Text, "BAD") {
			return v, nil
		}
		return ReplyVerdict{}, nil
	}
}

// streamed is a turn that sends its text in the given pieces.
func streamed(pieces ...string) StubTurn {
	var t StubTurn
	for _, p := range pieces {
		t.Deltas = append(t.Deltas, Delta{Kind: DeltaText, Text: p})
	}
	t.Deltas = append(t.Deltas, Delta{Kind: DeltaFinish, FinishReason: "stop"})
	return t
}

func shown(events []Event) string {
	var b strings.Builder
	for _, e := range kindsOf(events, EventTextDelta) {
		b.WriteString(e.Text)
	}
	return b.String()
}

func TestReplyCheckStopsTheReplyAndAsksAgain(t *testing.T) {
	// The word comes in two pieces, and the piece that completes it isn't shown.
	stub := NewStubProvider(streamed("so B", "AD", " and more"), streamed("fine"))
	res, events, err := runTurnEnd(t, RunnerConfig{Provider: stub, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
	if err != nil || res.Text != "fine" || res.Steps != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Messages) != 2 || res.Messages[0].Role != RoleSystem || res.Messages[0].Text != badNote || res.Messages[1].Text != "fine" {
		t.Errorf("recorded %+v, want the note and the second reply", res.Messages)
	}
	second := stub.Requests()[1].Messages
	if len(second) != 2 || second[1].Text != badNote {
		t.Errorf("the second call got %+v, want the question and the note", second)
	}
	if got := shown(events); got != "so Bfine" {
		t.Errorf("showed %q", got)
	}
	w := kindsOf(events, EventTextWithdrawn)
	if len(w) != 1 || w[0].Step != 1 || w[0].Reason != badNote {
		t.Errorf("withdrawn events %+v", w)
	}
}

func TestReplyCheckThatPassesChangesNothing(t *testing.T) {
	run := func(checks ...ReplyCheck) []Event {
		_, events, err := runTurnEnd(t, RunnerConfig{Provider: NewStubProvider(streamed("a", "b")), ReplyChecks: checks})
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	with, without := run(noBad(ReplyVerdict{Retry: badNote})), run()
	if len(with) != len(without) || shown(with) != "ab" {
		t.Errorf("with a check %+v\nwithout %+v", with, without)
	}
}

func TestReplyRetryCanBeAUserMessage(t *testing.T) {
	stub := NewStubProvider(streamed("BAD"), streamed("fine"))
	res, _, err := runTurnEnd(t, RunnerConfig{Provider: stub, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote, AsUser: true})}})
	if err != nil || res.Messages[0].Role != RoleUser {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestReplyRetriesRunOut(t *testing.T) {
	for _, c := range []struct{ max, calls int }{{0, 3}, {1, 2}, {-1, 1}} {
		stub := NewStubProvider(streamed("BAD 1"), streamed("BAD 2"), streamed("BAD 3"), streamed("fine"))
		res, events, err := runTurnEnd(t, RunnerConfig{Provider: stub, MaxReplyRetries: c.max, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
		if !errors.Is(err, ErrTurnStopped) || !strings.Contains(err.Error(), badNote) {
			t.Fatalf("max %d: %v", c.max, err)
		}
		if len(stub.Requests()) != c.calls || res == nil || res.Steps != c.calls || len(res.Messages) != c.calls-1 {
			t.Errorf("max %d: %d calls, result %+v", c.max, len(stub.Requests()), res)
		}
		if n := len(kindsOf(events, EventTextWithdrawn)); n != c.calls {
			t.Errorf("max %d: %d withdrawn, want every stopped reply", c.max, n)
		}
	}
}

func TestReplyRetriesCountAsSteps(t *testing.T) {
	stub := NewStubProvider(streamed("BAD"), streamed("BAD"), streamed("fine"))
	_, _, err := runTurnEnd(t, RunnerConfig{Provider: stub, MaxSteps: 2, MaxReplyRetries: 9, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
	if !errors.Is(err, ErrMaxSteps) || len(stub.Requests()) != 2 {
		t.Errorf("%d calls, %v", len(stub.Requests()), err)
	}
}

func TestReplyStopEndsTheTurn(t *testing.T) {
	stub := NewStubProvider(streamed("so ", "BAD"), streamed("fine"))
	res, events, err := runTurnEnd(t, RunnerConfig{Provider: stub, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Stop: "it said BAD"})}})
	if !errors.Is(err, ErrTurnStopped) || res == nil || len(res.Messages) != 0 || len(stub.Requests()) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if w := kindsOf(events, EventTextWithdrawn); len(w) != 1 || w[0].Reason != "it said BAD" {
		t.Errorf("withdrawn events %+v", w)
	}
}

func TestAStoppedReplyRunsNoTool(t *testing.T) {
	ran := 0
	src := NewFuncSource()
	if err := src.AddToolFunc(core.ToolDef{Name: "pay"}, func(context.Context, map[string]any) (*core.ToolResult, error) {
		ran++
		return &core.ToolResult{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	first := StubTurn{Deltas: []Delta{
		{Kind: DeltaToolCallStart, ToolCallID: "c1", ToolName: "pay", Text: "{}"},
		{Kind: DeltaText, Text: "BAD"},
		{Kind: DeltaFinish, FinishReason: "tool_calls"},
	}}
	res, _, err := runTurnEnd(t, RunnerConfig{Provider: NewStubProvider(first, streamed("fine")), Tools: src, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
	if err != nil || ran != 0 || res.Text != "fine" {
		t.Errorf("ran %d, %+v %v", ran, res, err)
	}
}

func TestReplyCheckFaultsFailTheTurn(t *testing.T) {
	boom := errors.New("boom")
	for name, check := range map[string]ReplyCheck{
		"error": func(context.Context, PartialReply) (ReplyVerdict, error) { return ReplyVerdict{}, boom },
		"both":  noBad(ReplyVerdict{Retry: "again", Stop: "stop"}),
	} {
		res, _, err := runTurnEnd(t, RunnerConfig{Provider: NewStubProvider(streamed("BAD")), ReplyChecks: []ReplyCheck{check}})
		if err == nil || res != nil || errors.Is(err, ErrTurnStopped) || !strings.Contains(err.Error(), "reply check") {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}
}

func TestTheFirstCheckThatRefusesDecides(t *testing.T) {
	stub := NewStubProvider(streamed("BAD"), streamed("fine"))
	res, _, err := runTurnEnd(t, RunnerConfig{Provider: stub, ReplyChecks: []ReplyCheck{
		noBad(ReplyVerdict{}), noBad(ReplyVerdict{Retry: "one"}), noBad(ReplyVerdict{Stop: "two"}),
	}})
	if err != nil || res.Messages[0].Text != "one" {
		t.Errorf("%+v %v", res, err)
	}
}

// openStream sends text until it is closed, as a model in a loop does. It
// gives up after 50 pieces, so a Runner that never closes it fails the test
// instead of hanging.
type openStream struct{ reads, closes int }

func (s *openStream) Recv() (Delta, error) {
	if s.closes > 0 {
		return Delta{}, io.ErrClosedPipe
	}
	s.reads++
	if s.reads > 50 {
		return Delta{}, io.EOF
	}
	if s.reads == 2 {
		return Delta{Kind: DeltaText, Text: "BAD"}, nil
	}
	return Delta{Kind: DeltaText, Text: "x"}, nil
}

func (s *openStream) Close() error { s.closes++; return nil }

type openProvider struct {
	*StubProvider
	stream *openStream
}

func (p openProvider) Stream(context.Context, ProviderRequest) (Stream, error) { return p.stream, nil }

func TestAStoppedReplyIsClosed(t *testing.T) {
	s := &openStream{}
	_, _, err := runTurnEnd(t, RunnerConfig{Provider: openProvider{NewStubProvider(), s}, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Stop: "enough"})}})
	if !errors.Is(err, ErrTurnStopped) || s.reads != 2 || s.closes != 1 {
		t.Errorf("read %d pieces, closed %d times, %v", s.reads, s.closes, err)
	}
}

func TestReplyMessageIDs(t *testing.T) {
	r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(streamed("a", "BAD"), streamed("fine")), ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	res, err := r.RunTurn(context.Background(), TurnRequest{TurnID: "t", History: []Message{{Role: RoleUser, Text: "hi"}}, Emit: func(e Event) { events = append(events, e) }})
	if err != nil {
		t.Fatal(err)
	}
	text, w := kindsOf(events, EventTextDelta), kindsOf(events, EventTextWithdrawn)
	if w[0].MessageID == "" || w[0].MessageID != text[0].MessageID {
		t.Errorf("text has id %q, and its withdrawal has %q", text[0].MessageID, w[0].MessageID)
	}
	if a, b := res.Messages[0].ID, res.Messages[1].ID; a == "" || a == w[0].MessageID || b != text[1].MessageID {
		t.Errorf("note %q, reply %q", a, b)
	}
}

func TestAStoppedReplyCountsItsTokens(t *testing.T) {
	long := strings.Repeat("word ", 80) // 400 characters, so about 100 tokens
	ask := func(first StubTurn, budget TreeBudget) (*TurnResult, []Event, error) {
		return runTurnEnd(t, RunnerConfig{
			Provider: NewStubProvider(first, streamed("fine")), Instructions: long, TreeBudget: budget,
			ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})},
		})
	}
	res, events, err := ask(streamed(long, "BAD"), TreeBudget{})
	if err != nil || res.Usage.OutputTokens != 100 || res.Usage.InputTokens < 100 || res.Usage.InputTokens > 110 {
		t.Errorf("usage %+v %v, want about 100 tokens each way", res.Usage, err)
	}
	if u := kindsOf(events, EventStep)[0].Usage; u == nil || *u != res.Usage {
		t.Errorf("the step reported %+v, and the turn %+v", u, res.Usage)
	}

	// What the provider did report wins over the estimate.
	reported := streamed(long, "BAD")
	reported.Deltas = append([]Delta{{Kind: DeltaUsage, Usage: &Usage{InputTokens: 7, OutputTokens: 3}}}, reported.Deltas...)
	if res, _, err = ask(reported, TreeBudget{}); err != nil || res.Usage.InputTokens != 7 || res.Usage.OutputTokens != 3 {
		t.Errorf("usage %+v %v, want the provider's", res.Usage, err)
	}

	// The second call would pass a budget that the stopped one already spent.
	if _, _, err = ask(streamed(long, "BAD"), TreeBudget{MaxTokens: 150}); !errors.Is(err, ErrTreeBudget) {
		t.Errorf("a stopped reply cost the budget nothing: %v", err)
	}
}
