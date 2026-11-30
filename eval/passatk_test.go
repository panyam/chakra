package eval

import (
	"math"
	"testing"
)

func TestPassAtKMatchesTheEstimator(t *testing.T) {
	for _, c := range []struct {
		n, c, k int
		want    float64
	}{
		{16, 0, 1, 0},
		{16, 16, 16, 1},
		{16, 4, 1, 0.25},
		{16, 1, 16, 1},
		{4, 1, 2, 0.5},
		{16, 4, 4, 1 - (12.0*11*10*9)/(16.0*15*14*13)},
		{4, 1, 5, 0},
	} {
		if got := PassAtK(c.n, c.c, c.k); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("PassAtK(%d, %d, %d) = %v, want %v", c.n, c.c, c.k, got, c.want)
		}
	}
}

func TestAReportsPassAtKAveragesItsCases(t *testing.T) {
	// a passes 1 of 4 runs, b none, c all.
	var cases []CaseReport
	for run := 0; run < 4; run++ {
		cases = append(cases,
			CaseReport{Case: "a", Run: run, Pass: run == 0, Tags: []string{"hop"}},
			CaseReport{Case: "b", Run: run, Tags: []string{"hop"}},
			CaseReport{Case: "c", Run: run, Pass: true, Tags: []string{"def"}},
		)
	}
	r := SuiteReport{Cases: cases, Repeats: 4}
	if p, n, ok := r.PassAtKEstimate(1, nil); !ok || n != 3 || math.Abs(p-(0.25+0+1)/3) > 1e-9 {
		t.Errorf("pass@1 = %v over %d, %v", p, n, ok)
	}
	if p, _, ok := r.PassAtKEstimate(4, nil); !ok || math.Abs(p-2.0/3) > 1e-9 {
		t.Errorf("pass@4 = %v, %v; want 2/3", p, ok)
	}
	hop := func(c CaseReport) bool { return len(c.Tags) > 0 && c.Tags[0] == "hop" }
	if p, n, ok := r.PassAtKEstimate(4, hop); !ok || n != 2 || math.Abs(p-0.5) > 1e-9 {
		t.Errorf("the hop cases' pass@4 = %v over %d, %v; want 0.5 over 2", p, n, ok)
	}
	if _, _, ok := r.PassAtKEstimate(8, nil); ok {
		t.Error("pass@8 from 4 runs should report false")
	}
}
