package wordprob

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

func TestAnswerOfReadsTheLastAnswerLine(t *testing.T) {
	for _, c := range []struct {
		text string
		want float64
		ok   bool
	}{
		{"16 - 3 - 4 = 9 eggs, at $2 each.\nAnswer: 18", 18, true},
		{"Answer: $1,250.50", 1250.5, true},
		{"First try Answer: 3\nNo wait.\nAnswer: 5", 5, true},
		{"She makes 18 dollars.", 18, true},
		{"I can't tell.", 0, false},
	} {
		got, ok := answerOf(c.text)
		if ok != c.ok || got != c.want {
			t.Errorf("answerOf(%q) = %v, %v; want %v, %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestTheStandInPassesHalf(t *testing.T) {
	l := Ladder()
	if len(l.Cases) != 50 {
		t.Fatalf("%d cases, want 50", len(l.Cases))
	}
	s := eval.Suite{Config: agent.RunnerConfig{Provider: Scripted(), Instructions: Instructions}, Cases: l.Cases}
	if r := s.Run(context.Background()); r.Passed != 25 {
		t.Errorf("the stand-in passed %d, want 25", r.Passed)
	}
}

func TestEvaluateRunsArithmeticOnly(t *testing.T) {
	for _, c := range []struct {
		expr string
		want float64
	}{
		{"16 - 3 - 4", 9},
		{"(16 - 3 - 4) * 2", 18},
		{"2 + 3 * 4", 14},
		{"1,250.5 / 2", 625.25},
		{"-3 + 5", 2},
		{"12 × 3 ÷ 4", 9},
		{"((2))", 2},
	} {
		got, err := evaluate(c.expr)
		if err != nil || got != c.want {
			t.Errorf("evaluate(%q) = %v, %v; want %v", c.expr, got, err, c.want)
		}
	}
	for _, expr := range []string{"", "1 / 0", "(1 + 2", "1 + 2)", "x + 1", "2 ^ 3", "os.Exit(1)"} {
		if got, err := evaluate(expr); err == nil {
			t.Errorf("evaluate(%q) = %v, want an error", expr, got)
		}
	}
}

func TestEachStepFixesAHabit(t *testing.T) {
	r, err := common.Climb(context.Background(), Agent(), common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{25, 40, 45, 50, 50, 50, 50}
	if len(r.Steps) != len(want) {
		t.Fatalf("%d steps, want %d", len(r.Steps), len(want))
	}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != want[i] {
			t.Errorf("%s: %d passed, want %d\n%s", s.Step, s.Report.Passed, want[i], r.Table())
		}
	}
}

func TestTheCheckedStepsStepOffersOnlyCalc(t *testing.T) {
	cfg, err := withCalc(agent.RunnerConfig{Instructions: cotInstructions})
	if err != nil {
		t.Fatal(err)
	}
	defs, err := cfg.Tools.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 1 || defs[0].Name != "calc" {
		t.Fatalf("tools %v, want calc alone", defs)
	}
	res, err := cfg.Tools.Call(context.Background(), "calc", map[string]any{"expr": "(16 - 3 - 4) * 2"})
	if err != nil || res.IsError || len(res.Content) == 0 {
		t.Fatalf("calc = %v, %v", res, err)
	}
	if !strings.HasSuffix(cfg.Instructions, calcRules) {
		t.Errorf("instructions %q don't end with the calc rules", cfg.Instructions)
	}
}

// The vote answers with the number most draws give, and keeps that draw's
// answer as the case's.
func TestTheVoteKeepsTheMajorityNumber(t *testing.T) {
	stub := agent.NewStubProvider(
		agent.StubTurn{Text: "Answer: 3"},
		agent.StubTurn{Text: "So it's 4.\nAnswer: 4"},
		agent.StubTurn{Text: "Answer: 5"},
		agent.StubTurn{Text: "Answer: 4"},
		agent.StubTurn{Text: "no idea"},
	)
	rs, err := vote(5)(context.Background(), agent.RunnerConfig{Provider: stub}, eval.Scenario{Name: "q", Turns: []string{"q"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Turn == nil {
		t.Fatalf("results %+v, want one with a turn", rs)
	}
	if got, _ := answerOf(rs[0].Turn.Text); got != 4 {
		t.Errorf("the vote answered %q, want a draw that says 4", rs[0].Turn.Text)
	}
	if n := len(stub.Requests()); n != 5 {
		t.Errorf("%d model calls, want 5", n)
	}
}

// The math ladder holds 50 MATH problems at levels 3 to 5, each with an
// integer answer the scorer reads exactly.
func TestTheMathLadderHasFiftyIntegerProblems(t *testing.T) {
	ps, err := mathProblems()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 50 {
		t.Fatalf("%d problems, want 50", len(ps))
	}
	for _, p := range ps {
		if _, err := strconv.Atoi(p.Answer); err != nil {
			t.Errorf("problem %d's answer %q isn't an integer", p.ID, p.Answer)
		}
	}
	l := MathLadder()
	s := eval.Suite{Config: agent.RunnerConfig{Provider: Scripted(), Instructions: Instructions}, Cases: l.Cases}
	if r := s.Run(context.Background()); r.Passed != 25 {
		t.Errorf("the stand-in passed %d of the math set, want 25", r.Passed)
	}
}

// seedLog answers "Answer: 4" and records the seed each call sent.
type seedLog struct {
	mu    sync.Mutex
	seeds []int
}

func (p *seedLog) ProviderCapabilities() agent.Capabilities { return agent.Capabilities{Seed: true} }

func (p *seedLog) turn(req agent.ProviderRequest) agent.StubTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if req.Seed != nil {
		p.seeds = append(p.seeds, *req.Seed)
	}
	return agent.StubTurn{Text: "Answer: 4"}
}

func (p *seedLog) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(p.turn(req)).Stream(ctx, req)
}

func (p *seedLog) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(p.turn(req)).Generate(ctx, req)
}

// Each repeat of the vote draws with its own seeds, so REPEATS measures
// how the vote varies rather than rerunning the same draws (#20).
func TestEachRepeatOfTheVoteDrawsNewSeeds(t *testing.T) {
	p := &seedLog{}
	s := eval.Suite{
		Config:  agent.RunnerConfig{Provider: p},
		Cases:   []eval.SuiteCase{eval.Single(eval.Case{Name: "q", Input: "q"}, answerScorer("4"))},
		Driver:  vote(5),
		Repeats: 2,
	}
	if r := s.Run(context.Background()); r.Passed != 2 {
		t.Fatalf("passed %d of 2", r.Passed)
	}
	if want := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}; !slices.Equal(p.seeds, want) {
		t.Errorf("seeds %v, want %v", p.seeds, want)
	}
}
