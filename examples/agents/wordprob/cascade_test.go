package wordprob

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/think"
)

// oracle answers every problem right and counts its calls.
type oracle struct{ calls atomic.Int32 }

func (o *oracle) turn(req agent.ProviderRequest) chakratest.StubTurn {
	o.calls.Add(1)
	if req.Instructions == checkInstructions {
		text := req.Messages[len(req.Messages)-1].Text
		got, _ := answerOf(text[strings.LastIndex(text, "Solution:"):])
		if p := theProblem(req.Messages); p != nil && strconv.FormatFloat(got, 'f', -1, 64) == p.Answer {
			return chakratest.StubTurn{Text: "Verdict: yes"}
		}
		return chakratest.StubTurn{Text: "Verdict: no"}
	}
	if p := theProblem(req.Messages); p != nil {
		return chakratest.StubTurn{Text: "Answer: " + p.Answer}
	}
	return chakratest.StubTurn{Text: "I don't know."}
}

func (o *oracle) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(o.turn(req)).Stream(ctx, req)
}

func (o *oracle) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return chakratest.NewStubProvider(o.turn(req)).Generate(ctx, req)
}

// The stand-in worker gets 10 of 50 wrong alone. Its vote fixes the
// misreads, and agrees on the slips, so the split-vote gate escalates
// nothing and scores the vote's 45. The logprob gates escalate exactly the
// 10 it got wrong, so a lead that is always right lifts them to 50 for 10
// calls each. The stand-in reports no usage, so the length gate keeps every
// answer. The lead judges all 50 answers rightly and fixes the 10.
func TestTheCascadeArmsOnTheStandIn(t *testing.T) {
	l, stop, err := CascadeLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	lead := &oracle{}
	r := l.Run(context.Background(), eval.Suite{Config: agent.RunnerConfig{Provider: lead, Instructions: Instructions}})
	var got []int
	for _, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		got = append(got, s.Report.Passed)
	}
	if want := []int{40, 45, 50, 50, 50, 40, 50, 50}; !slices.Equal(got, want) {
		t.Errorf("passed per arm = %v, want %v\n%s", got, want, r.Table())
	}
	if n := lead.calls.Load(); n != 10+10+10+(50+10)+50 {
		t.Errorf("the lead answered %d times, want 10 per logprob gate, 50 checks and 10 answers for the judge, and 50 alone", n)
	}
}

// check runs g on res, with no lead.
func check(t *testing.T, g gate, res *agent.TurnResult) think.CascadeVerdict {
	t.Helper()
	v, err := g(agent.RunnerConfig{})(context.Background(), agent.TurnRequest{}, res)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheLogprobGatesEscalateWithoutLogprobs(t *testing.T) {
	for name, g := range map[string]gate{"reply": replyAbove(-1), "answer": answerAbove(-1)} {
		if v := check(t, g, &agent.TurnResult{Text: "Answer: 4"}); v.OK {
			t.Errorf("%s gate kept an answer with no logprobs", name)
		}
	}
	lp := []agent.TokenLogprob{{Token: "Answer:", Logprob: -3}, {Token: " 4", Logprob: -0.5}}
	res := &agent.TurnResult{Text: "Answer: 4", Logprobs: lp}
	if v := check(t, answerAbove(-1), res); !v.OK || v.Score != -0.5 {
		t.Errorf("answer gate: %+v, want kept on its own token's -0.5", v)
	}
	if v := check(t, replyAbove(-1), res); v.OK || v.Score != -1.75 {
		t.Errorf("reply gate: %+v, want escalated on the reply's mean -1.75", v)
	}
}

func TestTheLengthGateEscalatesALongReply(t *testing.T) {
	if v := check(t, replyUnder(800), &agent.TurnResult{Usage: agent.Usage{OutputTokens: 801}}); v.OK || v.Score != 801 {
		t.Errorf("801 tokens: %+v, want escalated", v)
	}
	if v := check(t, replyUnder(800), &agent.TurnResult{Usage: agent.Usage{OutputTokens: 800}}); !v.OK {
		t.Errorf("800 tokens: %+v, want kept", v)
	}
}

func TestTheJudgeReadsItsLastVerdict(t *testing.T) {
	for text, want := range map[string]bool{
		"Verdict: yes":     true,
		"**Verdict:** Yes": true,
		"Verdict: yes\nOn reflection, Verdict: no": false,
		"It looks right.":                          false,
	} {
		lead := agent.RunnerConfig{Provider: chakratest.NewStubProvider(chakratest.StubTurn{Text: text})}
		v, err := judged(lead)(context.Background(), agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "q"}}}, &agent.TurnResult{Text: "Answer: 4"})
		if err != nil {
			t.Fatal(err)
		}
		if v.OK != want {
			t.Errorf("%q: kept %v, want %v", text, v.OK, want)
		}
	}
}
