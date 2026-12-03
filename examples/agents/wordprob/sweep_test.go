package wordprob

import (
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
	"github.com/panyam/chakra/eval"
)

// Ten cases. The worker gets the first four wrong, and its mean logprob
// rises with the case, so the mean ranks every right run above every wrong
// one. Its reply length ranks them the wrong way round. The lead gets every
// case right for 1M output tokens at $1 per million.
func TestSweepReplaysAThreshold(t *testing.T) {
	runs := map[eval.JournalKey]eval.CaseReport{}
	for i := range 10 {
		k := eval.JournalKey{Model: "m", Run: 0, Case: i, Name: "c"}
		k.Step = workerStep
		runs[k] = eval.CaseReport{
			Pass:     i >= 4,
			Logprobs: agent.LogprobStats{Tokens: 5, Mean: -1 + float64(i)/10, Min: -2},
			Usage:    map[string]agent.Usage{"w": {OutputTokens: 100 + i}},
		}
		k.Step = leadStep
		runs[k] = eval.CaseReport{Pass: true, Usage: map[string]agent.Usage{"lead": {OutputTokens: 1_000_000}}}
	}
	out, err := Sweep(runs, eval.Prices{"lead": connection.Price{Output: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for l := range strings.Lines(out) {
		lines = append(lines, strings.Join(strings.Fields(l), " "))
	}
	for _, want := range []string{
		"reply mean logprob 1.00",
		"reply length 0.00",
		"reply min logprob 0.50", // every run has the same min, so it ranks nothing
		"never 0/10 6.0/10 -",
		"reply mean logprob < -0.600 4/10 10.0/10 $4.0000",
		"reply min logprob < -2.00 0/10 6.0/10 $0.0000",
		"always 10/10 10.0/10 $10.0000",
	} {
		if n := strings.Count(strings.Join(lines, "\n")+"\n", want+"\n"); n != 1 {
			t.Errorf("the sweep has %d lines %q, want 1:\n%s", n, want, out)
		}
	}
}

func TestSweepWantsBothSteps(t *testing.T) {
	runs := map[eval.JournalKey]eval.CaseReport{{Step: workerStep}: {}}
	if _, err := Sweep(runs, nil); err == nil {
		t.Error("a journal with no lead step swept")
	}
}
