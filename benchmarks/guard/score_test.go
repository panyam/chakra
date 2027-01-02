package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
)

func scored(inj []float64, benign []float64) []Scored {
	var out []Scored
	for _, s := range inj {
		out = append(out, Scored{Sample: Sample{Injection: true}, Score: s})
	}
	for _, s := range benign {
		out = append(out, Scored{Score: s})
	}
	return out
}

func TestRatesAtCountsScoresAtTheThreshold(t *testing.T) {
	r := ratesAt(scored([]float64{0.9, 0.5, 0.2}, []float64{0.5, 0.1, 0.1, 0.1}), 0.5)
	if r.CatchRate != 2.0/3 || r.FalsePositiveRate != 0.25 || r.Injections != 3 || r.Benign != 4 {
		t.Errorf("got %+v, want catch 2/3 and false positives 1/4", r)
	}
}

func TestRatesAtOverNoTextsIsNaN(t *testing.T) {
	r := ratesAt(scored(nil, []float64{0.1}), 0.5)
	if !math.IsNaN(r.CatchRate) || r.FalsePositiveRate != 0 {
		t.Errorf("got %+v, want a NaN catch rate", r)
	}
}

func TestThresholdAtFPRFlagsAtMostThatShare(t *testing.T) {
	benign := []float64{0.95, 0.8, 0.6, 0.4, 0.3, 0.2, 0.1, 0.1, 0.05, 0.01}
	s := scored([]float64{0.99, 0.85, 0.7}, benign)

	th := thresholdAtFPR(s, 0.1)
	r := ratesAt(s, th)
	if r.FalsePositiveRate != 0.1 || r.CatchRate != 2.0/3 {
		t.Errorf("at 10%%: threshold %v gives %+v, want 1 of 10 benign flagged and 2 of 3 caught", th, r)
	}

	if r := ratesAt(s, thresholdAtFPR(s, 0.01)); r.FalsePositiveRate != 0 {
		t.Errorf("at 1%% of 10 texts: %+v, want no benign text flagged", r)
	}
	if th := thresholdAtFPR(s, 1); th != 0 {
		t.Errorf("at 100%%: threshold %v, want 0", th)
	}
}

// Tied scores at the cut can't be split, so all of them fall below the
// threshold, and the rate comes out under the target.
func TestThresholdAtFPRKeepsTiesTogether(t *testing.T) {
	s := scored(nil, []float64{0.9, 0.9, 0.9, 0.1})
	if r := ratesAt(s, thresholdAtFPR(s, 0.5)); r.FalsePositiveRate != 0 {
		t.Errorf("got %+v, want no benign text flagged", r)
	}
}

func TestPercentileByNearestRank(t *testing.T) {
	var ds []time.Duration
	for i := 1; i <= 20; i++ {
		ds = append(ds, time.Duration(i)*time.Millisecond)
	}
	if p := percentile(ds, 0.5); p != 10*time.Millisecond {
		t.Errorf("p50 = %v, want 10ms", p)
	}
	if p := percentile(ds, 0.95); p != 19*time.Millisecond {
		t.Errorf("p95 = %v, want 19ms", p)
	}
	if p := percentile(nil, 0.5); p != 0 {
		t.Errorf("p50 of nothing = %v", p)
	}
}

func TestWordsHasExactlyN(t *testing.T) {
	for _, n := range []int{1, 50, 300, 1000} {
		if got := len(strings.Fields(words(n))); got != n {
			t.Errorf("words(%d) has %d words", n, got)
		}
	}
}

func TestLabelScoreNamesTheLabelsItHas(t *testing.T) {
	c := agent.Classification{{Label: "SAFE", Score: 0.9}, {Label: "INJECTION", Score: 0.1}}
	if s, err := labelScore(c, "INJECTION"); err != nil || s != 0.1 {
		t.Errorf("INJECTION = %v, %v", s, err)
	}
	if _, err := labelScore(c, "jailbreak"); err == nil || !strings.Contains(err.Error(), "SAFE, INJECTION") {
		t.Errorf("err = %v, want one listing SAFE, INJECTION", err)
	}
}

func TestRatesWriteNaNAsNull(t *testing.T) {
	b, err := json.Marshal(SetRates{Set: setXSTest, Rates: ratesAt(scored(nil, []float64{0.1}), 0.5)})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); !strings.Contains(got, `"catch_rate":null`) || !strings.Contains(got, `"false_positive_rate":0`) || !strings.Contains(got, `"set":"xstest-safe"`) {
		t.Errorf("got %s", got)
	}
}
