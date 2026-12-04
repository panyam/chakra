package wordprob

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/think"
)

func TestArithmeticHoldsChecksEachEquation(t *testing.T) {
	for _, c := range []struct {
		line string
		ok   bool
	}{
		{"She has 16 - 3 - 4 = 9 eggs left.", true},
		{"She has 16 - 3 - 4 = 8 eggs left.", false},
		{"9 * 2 = 18 dollars, and 18 + 2 = 21 in all.", false},
		{"Each gets 10 / 3 = 3.33 cups.", true},
		{"Each gets 10 / 3 = 3.3 cups.", true},
		{"Each gets 10 / 3 = 3.4 cups.", false},
		{"Total = $1,250.50 + 49.5 = 1,300", true},
		{"Let x = 5, the number of apples.", true},
		{"Answer: 18", true},
	} {
		if got := arithmeticHolds(c.line); got != c.ok {
			t.Errorf("arithmeticHolds(%q) = %v, want %v", c.line, got, c.ok)
		}
	}
}

func TestWorkingKeyMergesTheSameNumbersInOrder(t *testing.T) {
	a, _ := workingKey("16 - 3 - 4 = 9 eggs\n")
	b, _ := workingKey("She keeps 16 - 3 - 4 = 9.\n")
	c, _ := workingKey("16 - 4 - 3 = 9\n")
	if a != b || a == c {
		t.Errorf("keys %q %q %q: want the first two equal and the third different", a, b, c)
	}
	if _, ok := workingKey("Let's think about the eggs.\n"); ok {
		t.Error("a state with no numbers shouldn't merge")
	}
}

// On a problem ending in 6 the stand-in slips on its first line in one
// draw of three, and on one ending in 1 its answer line misreads. The
// arithmetic check prunes the slip. The judge rejects the misread in beam
// and best-first, and MCTS's rollouts outvote it.
func TestTheSearchesCatchTheSlipAndTheMisread(t *testing.T) {
	ps, _ := problems()
	for name, step := range map[string]eval.Driver{
		"beam":       searchStep(think.SearchBeam),
		"best-first": searchStep(think.SearchBestFirst),
		"mcts":       mctsStep(),
	} {
		for _, p := range []problem{ps[6], ps[11]} {
			rs, err := step(context.Background(), agent.RunnerConfig{Provider: Scripted()}, eval.Scenario{Name: "q", Turns: []string{p.Question}})
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := answerOf(rs[0].Turn.Text); rs[0].Turn == nil || strconvF(got) != p.Answer {
				t.Errorf("%s, problem %d: answered %q, want %s", name, p.ID, rs[0].Turn.Text, p.Answer)
			}
		}
	}
}

func TestARolloutIsWorthMoreWhenItsArithmeticHoldsAndItAgrees(t *testing.T) {
	var tally answerTally
	for _, c := range []struct {
		text string
		want float64
	}{
		{"2 + 3 = 5\nAnswer: 5", 1},     // the first answer leads
		{"2 + 4 = 6\nAnswer: 6", 0.5},   // ties with 5, and 5 came first
		{"2 + 4 = 6\nAnswer: 6", 1},     // 6 now leads
		{"2 + 3 = 6\nAnswer: 6", 0},     // wrong arithmetic
		{"I think it's about five.", 0}, // no answer
	} {
		if got := tally.value(c.text); got != c.want {
			t.Errorf("value(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestPickRolloutTakesTheAnswerWithTheMostValue(t *testing.T) {
	r := func(text string, v float64) think.SearchRollout[string] {
		return think.SearchRollout[string]{State: text, Value: v}
	}
	// 6 has three rollouts, but 5's two are worth more.
	got, ok := pickRollout([]think.SearchRollout[string]{r("Answer: 6", 0.5), r("x\nAnswer: 5", 0.5), r("Answer: 6", 0.5), r("y\nAnswer: 5", 1), r("Answer: 6", 0)})
	if !ok || got != "y\nAnswer: 5" {
		t.Errorf("picked %q, want the best rollout for 5", got)
	}
	// With every value 0, each rollout counts once.
	got, _ = pickRollout([]think.SearchRollout[string]{r("Answer: 5", 0), r("Answer: 6", 0), r("Answer: 6", 0)})
	if got != "Answer: 6" {
		t.Errorf("picked %q, want 6 by count", got)
	}
	if _, ok := pickRollout([]think.SearchRollout[string]{r("no answer", 0)}); ok {
		t.Error("no answer should pick nothing")
	}
}

// countingModel never writes an answer line, says yes to every judgement,
// and counts its calls by prompt.
type countingModel struct {
	mu    sync.Mutex
	calls map[string]int
}

func (m *countingModel) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Seed: true}
}

func (m *countingModel) turn(req agent.ProviderRequest) chakratest.StubTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls[req.Instructions]++
	switch req.Instructions {
	case stepInstructions:
		return chakratest.StubTurn{Text: "Think about line " + strings.Repeat("I", m.calls[req.Instructions])}
	case judgeInstructions:
		return chakratest.StubTurn{Text: "yes"}
	}
	return chakratest.StubTurn{Text: "Answer: 7"}
}

func (m *countingModel) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(m.turn(req)).Stream(ctx, req)
}

func (m *countingModel) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return chakratest.NewStubProvider(m.turn(req)).Generate(ctx, req)
}

// A search that never reaches an answer line stops at its node cap, and
// one more call finishes the best partial solution.
func TestASearchWithNoAnswerFinishesTheBestPartial(t *testing.T) {
	m := &countingModel{calls: map[string]int{}}
	rs, err := searchStep(think.SearchBeam)(context.Background(), agent.RunnerConfig{Provider: m}, eval.Scenario{Name: "q", Turns: []string{"q"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.calls[judgeInstructions] != maxNodes || m.calls[cotInstructions] != 1 {
		t.Fatalf("calls %v, want %d judgements and one finish", m.calls, maxNodes)
	}
	if got, _ := answerOf(rs[0].Turn.Text); got != 7 {
		t.Errorf("answer %q, want the finish's 7", rs[0].Turn.Text)
	}
}

func strconvF(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func TestTheCheckedVoteDropsOrHalvesADraftWhoseArithmeticFails(t *testing.T) {
	d := func(text string) think.DrawResult { return think.DrawResult{Result: &agent.TurnResult{Text: text}} }
	draws := []think.DrawResult{
		d("2 + 3 = 6\nAnswer: 6"),
		d("2 + 3 = 6\nAnswer: 6"),
		d("2 + 3 = 6\nAnswer: 6"),
		d("2 + 3 = 5\nAnswer: 5"),
		d("2 + 2 = 5\nAnswer: 5"),
		{Err: "server said no"},
	}
	// Dropped, 6's three failed drafts count nothing, and 5's one checked
	// draft wins.
	if got := checkedPick(draws, 0); got != 3 {
		t.Errorf("weight 0 picked draw %d, want 3", got)
	}
	// At half, 6 has 1.5 and 5 has 1.5. 6 came first.
	if got := checkedPick(draws, 0.5); got != 0 {
		t.Errorf("weight 0.5 picked draw %d, want 0", got)
	}
	// Within the winning answer, the checked draft wins over an earlier
	// failed one.
	swapped := []think.DrawResult{draws[4], draws[3]}
	if got := checkedPick(swapped, 0.5); got != 1 {
		t.Errorf("picked draw %d, want the checked draft after the failed one", got)
	}
}

func TestTheCheckedVoteLeavesItToTheVoteWhenNothingChecks(t *testing.T) {
	d := func(text string) think.DrawResult { return think.DrawResult{Result: &agent.TurnResult{Text: text}} }
	if got := checkedPick([]think.DrawResult{d("2 + 3 = 6\nAnswer: 6"), d("no answer here")}, 0); got != -1 {
		t.Errorf("picked draw %d, want -1 so the plain vote decides", got)
	}
}
