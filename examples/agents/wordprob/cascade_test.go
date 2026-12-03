package wordprob

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// oracle answers every problem right and counts its calls.
type oracle struct{ calls atomic.Int32 }

func (o *oracle) turn(req agent.ProviderRequest) agent.StubTurn {
	o.calls.Add(1)
	if p := theProblem(req.Messages); p != nil {
		return agent.StubTurn{Text: "Answer: " + p.Answer}
	}
	return agent.StubTurn{Text: "I don't know."}
}

func (o *oracle) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(o.turn(req)).Stream(ctx, req)
}

func (o *oracle) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(o.turn(req)).Generate(ctx, req)
}

// The stand-in worker gets 10 of 50 wrong alone. Its vote fixes the
// misreads, and agrees on the slips, so the split-vote gate escalates
// nothing. The logprob gates escalate exactly the 10 it got wrong, so a
// lead that is always right lifts them to 50 for 10 calls each.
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
	if want := []int{40, 45, 45, 50, 50, 50}; !slices.Equal(got, want) {
		t.Errorf("passed per arm = %v, want %v\n%s", got, want, r.Table())
	}
	if n := lead.calls.Load(); n != 10+10+50 {
		t.Errorf("the lead answered %d times, want 10 per logprob gate and 50 alone", n)
	}
}

func TestSureAboveEscalatesWithoutLogprobs(t *testing.T) {
	gate := sureAbove(-1)
	if ok, _ := gate(&agent.TurnResult{Text: "Answer: 4"}); ok {
		t.Fatal("kept an answer with no logprobs")
	}
	lp := []agent.TokenLogprob{{Token: "Answer:", Logprob: -3}, {Token: " 4", Logprob: -0.5}}
	if ok, score := gate(&agent.TurnResult{Text: "Answer: 4", Logprobs: lp}); !ok || score != -0.5 {
		t.Fatalf("ok %v score %v, want the answer kept on its own token's -0.5", ok, score)
	}
}
