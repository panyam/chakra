package agent

import (
	"math"
	"strings"
)

// LogprobStats summarizes the log probabilities of a run of tokens (#18).
// A caller uses it as a confidence, for example to escalate a cheap model's
// answer when its Min falls below a threshold. Logprobs are on a natural-log
// scale, so 0 means certain and more negative means less sure.
type LogprobStats struct {
	// Tokens is how many tokens were scored. Zero means there was nothing
	// to score, and then Mean and Min are zero too and mean nothing.
	Tokens int `json:"tokens"`
	// Mean is the average logprob, which rates the span as a whole.
	Mean float64 `json:"mean"`
	// Min is the least likely token's logprob. One unsure digit in an
	// otherwise confident answer shows up here and not in Mean.
	Min float64 `json:"min"`
}

// StatsOf scores tokens. It returns the zero LogprobStats for none.
func StatsOf(tokens []TokenLogprob) LogprobStats {
	if len(tokens) == 0 {
		return LogprobStats{}
	}
	s := LogprobStats{Tokens: len(tokens), Min: math.Inf(1)}
	sum := 0.0
	for _, t := range tokens {
		sum += t.Logprob
		s.Min = min(s.Min, t.Logprob)
	}
	s.Mean = sum / float64(len(tokens))
	return s
}

// LogprobsAfter returns the tokens that carry text after the last
// occurrence of marker in the tokens' joined text. Picture a model that
// works a problem and ends with "Answer: 391". LogprobsAfter(tokens,
// "Answer:") keeps " 391" and the end of the reply, and StatsOf scores just
// the answer.
//
// Which span to score is an empirical question. On Qwen3 1.7B's MATH
// replies, the whole reply's mean ranks right answers above wrong ones far
// better than the answer does, since the model is as sure of a wrong
// number as a right one, and its doubt shows in the working
// (examples/agents/wordprob README).
//
// A token that straddles the end of the marker is kept. It returns false
// when marker isn't in the text.
func LogprobsAfter(tokens []TokenLogprob, marker string) ([]TokenLogprob, bool) {
	var text strings.Builder
	ends := make([]int, len(tokens))
	for i, t := range tokens {
		text.WriteString(t.Token)
		ends[i] = text.Len()
	}
	at := strings.LastIndex(text.String(), marker)
	if at < 0 {
		return nil, false
	}
	from := at + len(marker)
	for i, end := range ends {
		if end > from {
			return tokens[i:], true
		}
	}
	return nil, true
}
