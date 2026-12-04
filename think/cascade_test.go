package think

import (
	"context"
	"errors"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// tier answers with text and charges in input tokens.
func tier(name, text string, in int) CascadeTier {
	return CascadeTier{Name: name, Run: func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		return &agent.TurnResult{Text: text, Usage: agent.Usage{InputTokens: in}}, nil
	}}
}

// sure accepts an answer that says "sure".
func sure(_ context.Context, _ agent.TurnRequest, res *agent.TurnResult) (CascadeVerdict, error) {
	if strings.Contains(res.Text, "sure") {
		return CascadeVerdict{OK: true, Score: 1}, nil
	}
	return CascadeVerdict{}, nil
}

func TestACascadeKeepsTheCheapAnswerItAccepts(t *testing.T) {
	cheap, strong := tier("cheap", "sure: 4", 1), tier("strong", "4", 100)
	cheap.Accept = sure
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(context.Background(), agent.TurnRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tier != 0 || res.Result.Text != "sure: 4" || len(res.Attempts) != 1 || res.Attempts[0].Score != 1 {
		t.Fatalf("result = %+v, want the cheap tier alone", res)
	}
	if res.Usage.InputTokens != 1 {
		t.Fatalf("usage = %+v, want only the cheap tier's", res.Usage)
	}
}

func TestACascadeEscalatesARejectedAnswer(t *testing.T) {
	cheap, mid, strong := tier("cheap", "maybe 5", 1), tier("mid", "maybe 4", 10), tier("strong", "4", 100)
	cheap.Accept, mid.Accept = sure, sure
	strong.Accept = func(context.Context, agent.TurnRequest, *agent.TurnResult) (CascadeVerdict, error) {
		return CascadeVerdict{Score: 0.2}, nil
	}
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, mid, strong}}).Run(context.Background(), agent.TurnRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tier != 2 || res.Result.Text != "4" || len(res.Attempts) != 3 {
		t.Fatalf("result = %+v, want the last tier after two escalations", res)
	}
	if a := res.Attempts[2]; a.Accepted || a.Score != 0.2 {
		t.Fatalf("last attempt = %+v, want it scored and kept though Accept said no", a)
	}
	if res.Usage.InputTokens != 111 || res.UsageByTier["mid"].InputTokens != 10 {
		t.Fatalf("usage = %+v by tier %+v, want every tier counted", res.Usage, res.UsageByTier)
	}
}

func TestACascadeEscalatesPastATierThatFails(t *testing.T) {
	broken := CascadeTier{Name: "cheap", Run: func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		return nil, errors.New("server down")
	}}
	res, err := (&Cascade{Tiers: []CascadeTier{broken, tier("strong", "4", 100)}}).Run(context.Background(), agent.TurnRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tier != 1 || res.Attempts[0].Err != "server down" || res.Attempts[0].Accepted {
		t.Fatalf("result = %+v, want the failure recorded and the strong tier answering", res)
	}
}

func TestACascadeReturnsTheLastTiersError(t *testing.T) {
	broken := CascadeTier{Name: "strong", Run: func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		return nil, errors.New("quota")
	}}
	cheap := tier("cheap", "maybe", 1)
	cheap.Accept = sure
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, broken}}).Run(context.Background(), agent.TurnRequest{})
	if err == nil || err.Error() != "quota" {
		t.Fatalf("err = %v, want the last tier's", err)
	}
	if res == nil || len(res.Attempts) != 2 || res.Usage.InputTokens != 1 {
		t.Fatalf("result = %+v, want both attempts and the cheap tier's usage", res)
	}
}

func TestACascadeStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cheap := CascadeTier{Name: "cheap", Run: func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		cancel()
		return &agent.TurnResult{Text: "maybe"}, nil
	}, Accept: sure}
	ran := false
	strong := CascadeTier{Name: "strong", Run: func(context.Context, agent.TurnRequest) (*agent.TurnResult, error) {
		ran = true
		return &agent.TurnResult{}, nil
	}}
	if _, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(ctx, agent.TurnRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ran {
		t.Fatal("the strong tier ran after the context ended")
	}
}

func TestACascadeRunsRunnerTurns(t *testing.T) {
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: chakratest.NewStubProvider(chakratest.StubTurn{Text: "sure"})})
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&Cascade{Tiers: []CascadeTier{{Name: "stub", Run: r.RunTurn, Accept: sure}}}).Run(context.Background(),
		agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "q"}}})
	if err != nil || res.Result.Text != "sure" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestACascadeRefusesAMisconfiguration(t *testing.T) {
	for name, c := range map[string]Cascade{
		"no tiers": {},
		"no run":   {Tiers: []CascadeTier{{Name: "x"}}},
	} {
		if _, err := c.Run(context.Background(), agent.TurnRequest{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// A judge reads the question and the answer, spends its own tokens, and
// files them under its own name.
func TestACascadeJudgeSeesTheQuestionAndIsCounted(t *testing.T) {
	cheap, strong := tier("cheap", "5", 1), tier("strong", "4", 100)
	var asked string
	cheap.Accept = func(_ context.Context, req agent.TurnRequest, res *agent.TurnResult) (CascadeVerdict, error) {
		asked = req.History[0].Text
		return CascadeVerdict{OK: res.Text == "4", Usage: agent.Usage{InputTokens: 7}, By: "judge"}, nil
	}
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(context.Background(),
		agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "2+2?"}}})
	if err != nil {
		t.Fatal(err)
	}
	if asked != "2+2?" || res.Tier != 1 {
		t.Fatalf("judge saw %q, answered tier %d; want the question and an escalation", asked, res.Tier)
	}
	if res.Usage.InputTokens != 108 || res.UsageByTier["judge"].InputTokens != 7 || res.UsageByTier["cheap"].InputTokens != 1 {
		t.Fatalf("usage = %+v by tier %+v, want the judge's 7 under its own name", res.Usage, res.UsageByTier)
	}
}

func TestACascadeEscalatesWhenItsCheckFails(t *testing.T) {
	cheap, strong := tier("cheap", "sure: 5", 1), tier("strong", "4", 100)
	cheap.Accept = func(context.Context, agent.TurnRequest, *agent.TurnResult) (CascadeVerdict, error) {
		return CascadeVerdict{OK: true}, errors.New("judge down")
	}
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(context.Background(), agent.TurnRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tier != 1 || res.Attempts[0].Accepted || res.Attempts[0].Err != "judge down" {
		t.Fatalf("result = %+v, want the failed check recorded and the strong tier answering", res)
	}
}
