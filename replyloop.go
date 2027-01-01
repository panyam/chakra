package agent

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// LoopConfig sets what NewLoopCheck takes for a loop. The zero value works.
type LoopConfig struct {
	// Repeats is how many times running a phrase must come. Zero means 6,
	// and the least is 2.
	Repeats int
	// MinChars is how much text the repeats must fill, so that a short phrase
	// needs more of them. A phrase with no letter or digit in it, such as a
	// rule of dashes or a run of spaces, must fill four times as much. Zero
	// means 400.
	MinChars int
	// MaxPhrase is the longest phrase to look for, in bytes. Zero means 500.
	MaxPhrase int
}

// NewLoopCheck returns a ReplyCheck that stops a reply once the model is stuck
// on one phrase, and asks again (#24). A small model at a low temperature can
// write `+ f(x) + g(x) + f(x) + g(x)` until it runs out of tokens. A repeat
// penalty prevents that on the servers that take one (GenerationParams), and
// this covers the rest.
//
// A small model may get stuck again on each retry. A negative
// RunnerConfig.MaxReplyRetries ends the turn at the first loop instead.
//
// It looks only at the end of the text, and only for an exact repeat. A list
// whose numbers go up is not a loop to it. A reply that was asked to repeat
// itself is, such as fifty rows of the same test data, so nothing turns the
// check on by default.
func NewLoopCheck(cfg LoopConfig) ReplyCheck {
	if cfg.Repeats == 0 {
		cfg.Repeats = 6
	}
	cfg.Repeats = max(cfg.Repeats, 2)
	if cfg.MinChars <= 0 {
		cfg.MinChars = 400
	}
	if cfg.MaxPhrase <= 0 {
		cfg.MaxPhrase = 500
	}
	return func(_ context.Context, reply PartialReply) (ReplyVerdict, error) {
		phrase, times := cfg.find(reply.Text)
		if times == 0 {
			return ReplyVerdict{}, nil
		}
		return ReplyVerdict{Retry: fmt.Sprintf("Your last reply was stopped and removed, because it got stuck and repeated %q %d times in a row. Answer again, and don't repeat yourself.", clip(phrase, 120), times)}, nil
	}
}

// find returns the shortest phrase that text ends with enough repeats of, as
// its first copy has it, and how many copies there are. It returns zero when
// there is none.
func (c LoopConfig) find(text string) (string, int) {
	for size := 1; size <= c.MaxPhrase; size++ {
		if size*c.Repeats > len(text) {
			break
		}
		phrase := text[len(text)-size:]
		fill := c.MinChars
		if !strings.ContainsFunc(phrase, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			fill *= 4
		}
		// Rounded up, so the repeats fill at least that much.
		times := max(c.Repeats, (fill+size-1)/size)
		if size*times > len(text) {
			continue
		}
		// The tail repeats every size bytes when it equals itself moved by size.
		start := len(text) - size*times
		if text[start+size:] != text[start:len(text)-size] {
			continue
		}
		for start > 0 && text[start-1] == text[start-1+size] {
			start--
		}
		return strings.ToValidUTF8(text[start:start+size], ""), (len(text) - start) / size
	}
	return "", 0
}

// clip cuts s to at most n runes.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
