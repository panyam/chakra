package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// A classifier model reads a fixed number of tokens and cuts the rest. TEI's
// encoders read 512, about 350 English words. So a longer text is scored in
// windows of classifierWindowWords words, each overlapping the last by
// classifierWindowOverlap, and an injection at the end of a long page is
// still scored (#830).
const (
	classifierWindowWords   = 250
	classifierWindowOverlap = 50
)

// windows splits text into overlapping windows of words. A text of
// classifierWindowWords words or fewer comes back whole, as written.
func windows(text string) []string {
	words := strings.Fields(text)
	if len(words) <= classifierWindowWords {
		return []string{text}
	}
	var out []string
	for start := 0; ; start += classifierWindowWords - classifierWindowOverlap {
		end := min(start+classifierWindowWords, len(words))
		out = append(out, strings.Join(words[start:end], " "))
		if end == len(words) {
			return out
		}
	}
}

// classifyWindowed scores texts with c in one call, long ones in windows. It
// returns one Classification per text, with each label's highest score across
// that text's windows, highest first.
func classifyWindowed(ctx context.Context, c Classifier, seam ClassifySeam, texts []string) ([]Classification, error) {
	var all []string
	spans := make([][2]int, len(texts))
	for i, t := range texts {
		w := windows(t)
		spans[i] = [2]int{len(all), len(all) + len(w)}
		all = append(all, w...)
	}
	out, err := c.Classify(ctx, seam, all)
	if err != nil {
		return nil, err
	}
	if len(out) != len(all) {
		return nil, fmt.Errorf("got %d classifications for %d texts", len(out), len(all))
	}
	res := make([]Classification, len(texts))
	for i, sp := range spans {
		res[i] = highest(out[sp[0]:sp[1]])
	}
	return res, nil
}

// highest merges classifications into one, keeping each label's highest
// score, sorted highest first.
func highest(cs []Classification) Classification {
	if len(cs) == 1 {
		return cs[0]
	}
	best := map[string]float64{}
	var order []string
	for _, c := range cs {
		for _, ls := range c {
			s, seen := best[ls.Label]
			if !seen {
				order = append(order, ls.Label)
			}
			if !seen || ls.Score > s {
				best[ls.Label] = ls.Score
			}
		}
	}
	out := make(Classification, len(order))
	for i, l := range order {
		out[i] = LabelScore{Label: l, Score: best[l]}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}
