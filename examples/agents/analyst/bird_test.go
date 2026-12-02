package analyst

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// birdOrSkip skips a test when BIRD mini-dev isn't in BirdDir, unless
// BIRD_REQUIRED is set, as CI sets it after make fetch-bird.
func birdOrSkip(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(BirdDir(), "california_schools.sqlite")); err != nil {
		if os.Getenv("BIRD_REQUIRED") != "" {
			t.Fatalf("BIRD_REQUIRED is set and %v", err)
		}
		t.Skipf("no BIRD mini-dev in %s. Run make fetch-bird", BirdDir())
	}
}

func TestBirdStepsFixTheStandInsHabits(t *testing.T) {
	birdOrSkip(t)
	a, err := Agent().WithLadder("bird")
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.Climb(context.Background(), a, common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{0, 5, 16, 18, 19, 20}
	if len(r.Steps) != len(want) {
		t.Fatalf("%d steps, want %d", len(r.Steps), len(want))
	}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != want[i] {
			t.Errorf("%s passed %d, want %d", s.Step, s.Report.Passed, want[i])
		}
	}
	if t.Failed() {
		t.Log(r.Table())
	}
}

// The hard slice climbs on the stand-in as the first does, but its questions
// name no places in quotes, so the sample rows fix nothing on it.
func TestBirdHardStepsFixTheStandInsHabits(t *testing.T) {
	birdOrSkip(t)
	a, err := Agent().WithLadder("bird-hard")
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.Climb(context.Background(), a, common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{0, 12, 12, 14, 16, 17}
	if len(r.Steps) != len(want) {
		t.Fatalf("%d steps, want %d", len(r.Steps), len(want))
	}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != want[i] {
			t.Errorf("%s passed %d, want %d", s.Step, s.Report.Passed, want[i])
		}
	}
	if t.Failed() {
		t.Log(r.Table())
	}
}

// A BIRD question goes to the model with its evidence, and a one-value
// gold answer is graded on the report too.
func TestBirdQuestionsCarryTheirEvidence(t *testing.T) {
	birdOrSkip(t)
	l, stop, err := BirdLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if len(l.Cases) != len(birdSetNamed("bird").ids) {
		t.Fatalf("%d cases, want %d", len(l.Cases), len(birdSetNamed("bird").ids))
	}
	first := l.Cases[0]
	if turn := first.Scenario.Turns[0]; turn == first.Scenario.Name || !strings.Contains(turn, "Hint: SAT excellence rate") {
		t.Errorf("the first question goes out without its evidence: %q", turn)
	}
	if names := scorerNames(first); !names["Report"] {
		t.Errorf("question 0's gold answer is one value, so its report should be graded; scorers %v", names)
	}
}

func scorerNames(c eval.SuiteCase) map[string]bool {
	out := map[string]bool{}
	for _, s := range c.Scorers(nil) {
		out[s.Score(eval.Result{}).Name] = true
	}
	return out
}
