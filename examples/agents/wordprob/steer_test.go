package wordprob

import (
	"context"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// On the stand-in, the worker alone misreads and slips, and MCTS and the
// lead steering it fix both. The stand-in leads too, so alone it scores as
// the worker does.
func TestTheSteerArmsOnTheStandIn(t *testing.T) {
	l, stop, err := SteerLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	r := l.Run(context.Background(), eval.Suite{Config: agent.RunnerConfig{Provider: Scripted(), Instructions: Instructions}})
	var got []int
	for _, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		got = append(got, s.Report.Passed)
	}
	if want := []int{40, 50, 50, 40, 40}; !slices.Equal(got, want) {
		t.Errorf("passed per arm = %v, want %v\n%s", got, want, r.Table())
	}
}

// The lead arms run the lead alone, so a lead that answers without tools
// passes there, and fails only on the steer arm.
func TestTheLeadArmsRunTheLeadAlone(t *testing.T) {
	l, stop, err := SteerLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ps, err := mathProblems()
	if err != nil {
		t.Fatal(err)
	}
	l.Cases = l.Cases[:1]
	answer := chakratest.StubTurn{Text: "Answer: " + ps[0].Answer}
	lead := chakratest.NewStubProvider(answer, answer, answer)
	r := l.Run(context.Background(), eval.Suite{Config: agent.RunnerConfig{Provider: lead, Instructions: Instructions}})
	var got []int
	for _, s := range r.Steps[2:] {
		got = append(got, s.Report.Passed)
	}
	if want := []int{0, 1, 1}; !slices.Equal(got, want) {
		t.Errorf("passed on steer, lead CoT, lead high effort = %v, want %v\n%s", got, want, r.Table())
	}
}

// The lead can pass the worker only lines the worker proposed, so it can't
// write the solution itself.
func TestSteeringRefusesALineTheWorkerDidNotPropose(t *testing.T) {
	st := &steering{lines: map[string]bool{"2 + 2 = 4": true}, answers: map[float64]bool{}}
	if got, err := st.check("1. 2 + 2 = 4  [arithmetic wrong]\n"); err != nil || got != "2 + 2 = 4\n" {
		t.Errorf("check of a proposed line = %q, %v; want it back, with no error", got, err)
	}
	if _, err := st.check("2 + 2 = 4\n4 * 3 = 12"); err == nil || !strings.Contains(err.Error(), "4 * 3 = 12") {
		t.Errorf("check of a line the worker didn't propose: err = %v, want one naming the line", err)
	}
}

// A lead that answers without calling finish gets no answer, so the steer
// arm measures the worker's answers only.
func TestAnAnswerNoFinishReturnedDoesNotCount(t *testing.T) {
	ps, err := mathProblems()
	if err != nil {
		t.Fatal(err)
	}
	p := ps[0]
	lead := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Answer: " + p.Answer})
	d := steerStep(common.Model{Provider: Scripted(), Name: "scripted worker"})
	rs, err := d(context.Background(), agent.RunnerConfig{Provider: lead}, eval.Scenario{Name: "p", Turns: []string{p.Question}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Turn == nil {
		t.Fatalf("results = %+v, want one with a turn", rs)
	}
	if _, ok := answerOf(rs[0].Turn.Text); ok {
		t.Errorf("text = %q, want no answer in it", rs[0].Turn.Text)
	}
}
