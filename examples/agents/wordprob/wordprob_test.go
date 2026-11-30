package wordprob

import (
	"context"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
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
