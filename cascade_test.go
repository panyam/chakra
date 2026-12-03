package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// tier answers with text and charges in input tokens.
func tier(name, text string, in int) CascadeTier {
	return CascadeTier{Name: name, Run: func(context.Context, TurnRequest) (*TurnResult, error) {
		return &TurnResult{Text: text, Usage: Usage{InputTokens: in}}, nil
	}}
}

// sure accepts an answer that says "sure".
func sure(res *TurnResult) (bool, float64) {
	if strings.Contains(res.Text, "sure") {
		return true, 1
	}
	return false, 0
}

func TestACascadeKeepsTheCheapAnswerItAccepts(t *testing.T) {
	cheap, strong := tier("cheap", "sure: 4", 1), tier("strong", "4", 100)
	cheap.Accept = sure
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(context.Background(), TurnRequest{})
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
	strong.Accept = func(*TurnResult) (bool, float64) { return false, 0.2 }
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, mid, strong}}).Run(context.Background(), TurnRequest{})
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
	broken := CascadeTier{Name: "cheap", Run: func(context.Context, TurnRequest) (*TurnResult, error) {
		return nil, errors.New("server down")
	}}
	res, err := (&Cascade{Tiers: []CascadeTier{broken, tier("strong", "4", 100)}}).Run(context.Background(), TurnRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tier != 1 || res.Attempts[0].Err != "server down" || res.Attempts[0].Accepted {
		t.Fatalf("result = %+v, want the failure recorded and the strong tier answering", res)
	}
}

func TestACascadeReturnsTheLastTiersError(t *testing.T) {
	broken := CascadeTier{Name: "strong", Run: func(context.Context, TurnRequest) (*TurnResult, error) {
		return nil, errors.New("quota")
	}}
	cheap := tier("cheap", "maybe", 1)
	cheap.Accept = sure
	res, err := (&Cascade{Tiers: []CascadeTier{cheap, broken}}).Run(context.Background(), TurnRequest{})
	if err == nil || err.Error() != "quota" {
		t.Fatalf("err = %v, want the last tier's", err)
	}
	if res == nil || len(res.Attempts) != 2 || res.Usage.InputTokens != 1 {
		t.Fatalf("result = %+v, want both attempts and the cheap tier's usage", res)
	}
}

func TestACascadeStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cheap := CascadeTier{Name: "cheap", Run: func(context.Context, TurnRequest) (*TurnResult, error) {
		cancel()
		return &TurnResult{Text: "maybe"}, nil
	}, Accept: sure}
	ran := false
	strong := CascadeTier{Name: "strong", Run: func(context.Context, TurnRequest) (*TurnResult, error) {
		ran = true
		return &TurnResult{}, nil
	}}
	if _, err := (&Cascade{Tiers: []CascadeTier{cheap, strong}}).Run(ctx, TurnRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ran {
		t.Fatal("the strong tier ran after the context ended")
	}
}

func TestACascadeRunsRunnerTurns(t *testing.T) {
	r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(StubTurn{Text: "sure"})})
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&Cascade{Tiers: []CascadeTier{{Name: "stub", Run: r.RunTurn, Accept: sure}}}).Run(context.Background(),
		TurnRequest{History: []Message{{Role: RoleUser, Text: "q"}}})
	if err != nil || res.Result.Text != "sure" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestACascadeRefusesAMisconfiguration(t *testing.T) {
	for name, c := range map[string]Cascade{
		"no tiers": {},
		"no run":   {Tiers: []CascadeTier{{Name: "x"}}},
	} {
		if _, err := c.Run(context.Background(), TurnRequest{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
