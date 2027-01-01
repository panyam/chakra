package host

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// judgeExt contributes turn-end hooks and records what its TurnEnder hears.
type judgeExt struct {
	BaseExtension
	hooks []agent.TurnEndHook

	mu        sync.Mutex
	endResult *agent.TurnResult
	endErr    error
}

func (*judgeExt) Name() string                        { return "judge" }
func (e *judgeExt) TurnEndHooks() []agent.TurnEndHook { return e.hooks }

func (e *judgeExt) TurnEnd(_ context.Context, result *agent.TurnResult, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endResult, e.endErr = result, err
}

// The hook refuses the first answer, so the model is asked again and the
// second answer is the turn's.
func TestExtensionTurnEndHookJudgesTheAnswer(t *testing.T) {
	calls := 0
	ext := &judgeExt{hooks: []agent.TurnEndHook{func(_ context.Context, info agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
		calls++
		if info.Text == "done" {
			return agent.TurnEndVerdict{Continue: "the tests are still red"}, nil
		}
		return agent.TurnEndVerdict{}, nil
	}}}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "done"}, chakratest.StubTurn{Text: "fixed it"})
	app := extApp(t, stub, ext)

	if err := app.RunTurn(context.Background(), "fix the tests"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("hook ran %d times, want 2", calls)
	}
	last := app.history[len(app.history)-1]
	if last.Role != agent.RoleAssistant || last.Text != "fixed it" {
		t.Fatalf("last message = %+v, want the second answer", last)
	}
}

// A hook's Stop ends the turn with ErrTurnStopped. The turn keeps its
// messages with the refused answer last, as a step-capped turn does, and the
// next turn sees them.
func TestStoppedTurnStaysInHistory(t *testing.T) {
	ext := &judgeExt{hooks: []agent.TurnEndHook{func(context.Context, agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
		return agent.TurnEndVerdict{Stop: "same draft again"}, nil
	}}}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "draft"}, chakratest.StubTurn{Text: "next"})
	var out strings.Builder
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), &out, strings.NewReader(""), WithProvider(stub), WithExtension(ext))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	err = app.RunTurn(context.Background(), "translate this")
	if !errors.Is(err, agent.ErrTurnStopped) {
		t.Fatalf("want ErrTurnStopped, got %v", err)
	}
	if len(app.history) != 2 {
		t.Fatalf("stopped turn kept %d messages, want 2: %+v", len(app.history), app.history)
	}
	if app.history[0].Text != "translate this" || app.history[1].Text != "draft" {
		t.Fatalf("history = %+v, want the user message then the refused answer", app.history)
	}
	if !strings.Contains(out.String(), "same draft again") {
		t.Fatalf("transcript missing the stop reason:\n%s", out.String())
	}

	ext.mu.Lock()
	endResult, endErr := ext.endResult, ext.endErr
	ext.mu.Unlock()
	if endResult == nil || !errors.Is(endErr, agent.ErrTurnStopped) {
		t.Fatalf("TurnEnder heard (%+v, %v), want the partial result and ErrTurnStopped", endResult, endErr)
	}

	if err := app.RunTurn(context.Background(), "try again"); !errors.Is(err, agent.ErrTurnStopped) {
		t.Fatalf("second turn: want ErrTurnStopped, got %v", err)
	}
	reqs := stub.Requests()
	next := reqs[len(reqs)-1].Messages
	if len(next) != 3 || next[1].Text != "draft" || next[2].Text != "try again" {
		t.Fatalf("next turn sent %+v, want the stopped turn then the new input", next)
	}
}

// gateExt checks replies while they stream.
type gateExt struct {
	BaseExtension
	check agent.ReplyCheck
}

func (*gateExt) Name() string                      { return "gate" }
func (e *gateExt) ReplyChecks() []agent.ReplyCheck { return []agent.ReplyCheck{e.check} }

// The next turn sends the note and the second reply. The stopped one is gone,
// and the terminal says so.
func TestExtensionReplyCheckStopsAReply(t *testing.T) {
	ext := &gateExt{check: func(_ context.Context, r agent.PartialReply) (agent.ReplyVerdict, error) {
		if strings.Contains(r.Text, "approved") {
			return agent.ReplyVerdict{Retry: "nobody approved it"}, nil
		}
		return agent.ReplyVerdict{}, nil
	}}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Deltas: []agent.Delta{{Kind: agent.DeltaText, Text: "Your refund "}, {Kind: agent.DeltaText, Text: "is approved."}}},
		chakratest.StubTurn{Text: "I asked for approval."}, chakratest.StubTurn{Text: "bye"})
	var out strings.Builder
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), &out, strings.NewReader(""), WithProvider(stub), WithExtension(ext))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, in := range []string{"refund me", "thanks"} {
		if err := app.RunTurn(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, m := range stub.Requests()[2].Messages {
		got = append(got, m.Text)
	}
	if want := "refund me|nobody approved it|I asked for approval.|thanks"; strings.Join(got, "|") != want {
		t.Errorf("the next turn sent %q, want %q", got, want)
	}
	if !strings.Contains(out.String(), "Your refund \n") || !strings.Contains(out.String(), "reply withdrawn: nobody approved it") {
		t.Errorf("the terminal showed %q", out.String())
	}
}

// With a hold, the terminal never prints the sentence that the check refused.
func TestHoldReplyReachesTheRunner(t *testing.T) {
	ext := &gateExt{check: func(_ context.Context, r agent.PartialReply) (agent.ReplyVerdict, error) {
		if strings.Contains(r.Ready, "approved") {
			return agent.ReplyVerdict{Retry: "nobody agreed to it"}, nil
		}
		return agent.ReplyVerdict{}, nil
	}}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Let me look. Your refund is approved."}, chakratest.StubTurn{Text: "I asked first."})
	var out strings.Builder
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.HoldReply = agent.HoldSentence
	app, err := NewApp(cfg, &out, strings.NewReader(""), WithProvider(stub), WithExtension(ext))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "refund me"); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "approved") || !strings.Contains(got, "Let me look. \n") || !strings.Contains(got, "reply cut short: nobody agreed to it") {
		t.Errorf("the terminal showed %q", got)
	}
}
