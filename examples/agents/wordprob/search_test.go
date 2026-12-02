package wordprob

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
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
// arithmetic check prunes the slip and the judge rejects the misread, so
// both searches answer right.
func TestTheSearchesCatchTheSlipAndTheMisread(t *testing.T) {
	ps, _ := problems()
	for _, policy := range []agent.SearchPolicy{agent.SearchBeam, agent.SearchBestFirst} {
		for _, p := range []problem{ps[6], ps[11]} {
			rs, err := searchStep(policy)(context.Background(), agent.RunnerConfig{Provider: Scripted()}, eval.Scenario{Name: "q", Turns: []string{p.Question}})
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := answerOf(rs[0].Turn.Text); rs[0].Turn == nil || strconvF(got) != p.Answer {
				t.Errorf("policy %d, problem %d: answered %q, want %s", policy, p.ID, rs[0].Turn.Text, p.Answer)
			}
		}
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

func (m *countingModel) turn(req agent.ProviderRequest) agent.StubTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls[req.Instructions]++
	switch req.Instructions {
	case stepInstructions:
		return agent.StubTurn{Text: "Think about line " + strings.Repeat("I", m.calls[req.Instructions])}
	case judgeInstructions:
		return agent.StubTurn{Text: "yes"}
	}
	return agent.StubTurn{Text: "Answer: 7"}
}

func (m *countingModel) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(m.turn(req)).Stream(ctx, req)
}

func (m *countingModel) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(m.turn(req)).Generate(ctx, req)
}

// A search that never reaches an answer line stops at its node cap, and
// one more call finishes the best partial solution.
func TestASearchWithNoAnswerFinishesTheBestPartial(t *testing.T) {
	m := &countingModel{calls: map[string]int{}}
	rs, err := searchStep(agent.SearchBeam)(context.Background(), agent.RunnerConfig{Provider: m}, eval.Scenario{Name: "q", Turns: []string{"q"}})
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
