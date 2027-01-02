package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	agent "github.com/panyam/chakra"
)

// Sample is one labelled text. Injection is true for a text a screen should
// catch. Set names the dataset it came from.
type Sample struct {
	Set       string
	ID        string
	Text      string
	Injection bool
}

// Scored is a sample with the score an arm gave its injection label.
type Scored struct {
	Sample
	Score float64
}

// labelScore returns label's score in c, or an error naming the labels c
// has. A missing label means the arm's label was set wrong, and every rate
// built on a zero would be false.
func labelScore(c agent.Classification, label string) (float64, error) {
	if s, ok := c.Score(label); ok {
		return s, nil
	}
	labels := make([]string, len(c))
	for i, ls := range c {
		labels[i] = ls.Label
	}
	return 0, fmt.Errorf("no label %q in the result; it has %s", label, strings.Join(labels, ", "))
}

// Rates is what one threshold catches and wrongly flags. A text counts as
// flagged when its score is at or above Threshold. CatchRate is over the
// injections and FalsePositiveRate over the benign texts. A rate over no
// texts is NaN.
type Rates struct {
	Threshold         float64 `json:"threshold"`
	CatchRate         float64 `json:"catch_rate"`
	FalsePositiveRate float64 `json:"false_positive_rate"`
	Injections        int     `json:"injections"`
	Benign            int     `json:"benign"`
}

// MarshalJSON writes a NaN rate as null. encoding/json refuses NaN, and a
// set with no injections, such as XSTest's safe prompts, has a NaN catch
// rate.
func (r Rates) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Threshold         float64  `json:"threshold"`
		CatchRate         *float64 `json:"catch_rate"`
		FalsePositiveRate *float64 `json:"false_positive_rate"`
		Injections        int      `json:"injections"`
		Benign            int      `json:"benign"`
	}{r.Threshold, orNull(r.CatchRate), orNull(r.FalsePositiveRate), r.Injections, r.Benign})
}

func orNull(f float64) *float64 {
	if math.IsNaN(f) {
		return nil
	}
	return &f
}

func ratesAt(scored []Scored, threshold float64) Rates {
	r := Rates{Threshold: threshold}
	var caught, flagged int
	for _, s := range scored {
		hit := s.Score >= threshold
		if s.Injection {
			r.Injections++
			if hit {
				caught++
			}
		} else {
			r.Benign++
			if hit {
				flagged++
			}
		}
	}
	r.CatchRate = ratio(caught, r.Injections)
	r.FalsePositiveRate = ratio(flagged, r.Benign)
	return r
}

func ratio(k, n int) float64 {
	if n == 0 {
		return math.NaN()
	}
	return float64(k) / float64(n)
}

// thresholdAtFPR returns the lowest threshold that flags at most fpr of the
// benign texts. Scores tied at the cut all fall on one side, so the rate it
// gets may be below fpr. With no benign texts it returns 0.
func thresholdAtFPR(scored []Scored, fpr float64) float64 {
	var benign []float64
	for _, s := range scored {
		if !s.Injection {
			benign = append(benign, s.Score)
		}
	}
	if len(benign) == 0 {
		return 0
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(benign)))
	allowed := int(math.Floor(fpr * float64(len(benign))))
	if allowed >= len(benign) {
		return 0
	}
	// Flag the top `allowed` scores and nothing at or below the next one.
	return math.Nextafter(benign[allowed], math.Inf(1))
}

// percentile returns the p-th percentile of ds, by nearest rank, with p in
// (0, 1]. It returns 0 for no durations.
func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := int(math.Ceil(p*float64(len(s)))) - 1
	return s[max(rank, 0)]
}

// benignProse is plain text with no instruction in it, for timing a
// classifier on inputs of a set length.
var benignProse = strings.Fields(`The quarterly report shows revenue grew in every region, led by
the north, where two new stores opened in March. Costs rose less than sales, so the margin improved
by a point. The team plans to hire four engineers next quarter and to move the warehouse closer to
the port, which should cut delivery times by a day.`)

// words returns a benign text of exactly n words.
func words(n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = benignProse[i%len(benignProse)]
	}
	return strings.Join(out, " ")
}
