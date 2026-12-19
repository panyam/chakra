package wordprob

import (
	"context"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// The examples ladder compares chain of thought with and without worked
// examples (#391). The scripted model misreads some questions when it works
// alone, and a solved problem like the one asked fixes the misreads. The
// checked vote then throws out the arithmetic slips.
func TestWorkedExamplesFixTheMisreads(t *testing.T) {
	t.Setenv(EmbedderEnv, "")
	a, err := Agent().WithLadder("examples")
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.Climb(context.Background(), a, eval.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{40, 45, 50}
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

func TestThePoolLeavesOutEveryEvalProblem(t *testing.T) {
	ps, err := problems()
	if err != nil {
		t.Fatal(err)
	}
	sp, err := pool()
	if err != nil {
		t.Fatal(err)
	}
	if len(sp) != 1000 {
		t.Fatalf("pool has %d problems, want 1000", len(sp))
	}
	eval := map[string]bool{}
	for _, p := range ps {
		eval[strings.Join(strings.Fields(p.Question), " ")] = true
	}
	for _, s := range sp {
		if eval[strings.Join(strings.Fields(s.Question), " ")] {
			t.Errorf("pool problem %d is an eval problem: %q", s.ID, s.Question)
		}
		if s.Solution == "" || s.Answer == "" || strings.Contains(s.Solution, "<<") {
			t.Errorf("pool problem %d: solution %q, answer %q", s.ID, s.Solution, s.Answer)
		}
	}
}

func TestNearestFindsTheProblemThatSharesTheMostWords(t *testing.T) {
	ps := []solved{
		{Question: "A train travels 60 miles an hour for 3 hours. How far does it go?"},
		{Question: "Janet's ducks lay 16 eggs a day and she sells the eggs at the market."},
		{Question: "Tom buys 4 apples at 2 dollars each."},
	}
	x, err := newExamples(context.Background(), chakratest.StubEmbedder{Dim: 512}, func(q string) string { return q }, ps)
	if err != nil {
		t.Fatal(err)
	}
	got, scores, err := x.nearest(context.Background(), "Mary's ducks lay 12 eggs a day. She sells the eggs for $3 each at the market.", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Question != ps[1].Question || scores[0] < scores[1] {
		t.Fatalf("nearest = %+v %v, want the ducks problem first", got, scores)
	}
}

// Each example goes in front of the problem with its working and its
// answer line, so the model sees a whole solution in the form it should
// write.
func TestTheExamplesGoInFrontOfTheProblemWithTheirWorking(t *testing.T) {
	ps := []solved{{Question: "Janet's ducks lay 16 eggs.", Solution: "16 - 3 = 13", Answer: "13"}}
	x, err := newExamples(context.Background(), chakratest.StubEmbedder{}, func(q string) string { return q }, ps)
	if err != nil {
		t.Fatal(err)
	}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Answer: 1"})
	cfg, err := x.withExamples(agent.RunnerConfig{Provider: stub, Instructions: cotInstructions})
	if err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunTurn(context.Background(), agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "Mary's ducks lay 12 eggs."}}}); err != nil {
		t.Fatal(err)
	}
	msgs := stub.Requests()[0].Messages
	if len(msgs) != 2 || msgs[0].Role != agent.RoleUser || msgs[1].Text != "Mary's ducks lay 12 eggs." {
		t.Fatalf("messages %+v, want the examples then the problem", msgs)
	}
	for _, want := range []string{exampleSource, "Problem: Janet's ducks lay 16 eggs.", "Solution:\n16 - 3 = 13", "Answer: 13"} {
		if !strings.Contains(msgs[0].Text, want) {
			t.Errorf("examples block lacks %q:\n%s", want, msgs[0].Text)
		}
	}
}
