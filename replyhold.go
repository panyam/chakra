package agent

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ReplyHold says how much of a reply the Runner keeps back before it shows
// any (RunnerConfig.HoldReply, #629).
type ReplyHold string

const (
	// HoldNone shows each piece as it comes.
	HoldNone ReplyHold = ""
	// HoldSentence shows one whole sentence at a time. If a check stops the
	// reply later, the sentences already shown stay in the record, because
	// whoever heard them can't unhear them. A sentence ends at a line break,
	// or at a full stop, a question mark or an exclamation mark with a space
	// after it. That also splits after "Dr. ", and "3.5" stays whole. Text
	// also comes out when the model turns from it to a tool call or to
	// thinking. For the same reason, a reply that goes silent or breaks off after
	// a sentence was shown fails the turn, where the Runner would otherwise ask
	// again (ErrReplySilent, ErrReplyCut).
	HoldSentence ReplyHold = "sentence"
	// HoldAll shows nothing until the reply is complete.
	HoldAll ReplyHold = "reply"
)

// stoppedReply is a reply that a ReplyCheck stopped. kept is what was shown
// and can't be taken back. The zero value means no check stopped it.
type stoppedReply struct {
	verdict ReplyVerdict
	kept    string
}

// replyGate stands between one reply's text and the surfaces. It runs the
// checks, and holds text back as RunnerConfig.HoldReply says.
type replyGate struct {
	r    *Runner
	step int
	emit func(Event)
	// text is the whole reply so far, and passed is how much of it was shown.
	// Both are kept in one buffer, so a piece costs no copy of the rest.
	text   strings.Builder
	passed int
	// rewritten says that a check changed the text.
	rewritten bool
}

func (g *replyGate) shown() string { return g.text.String()[:g.passed] }
func (g *replyGate) held() string  { return g.text.String()[g.passed:] }

// kept is what a stopped reply leaves behind. Only HoldSentence promises that
// shown text stays.
func (g *replyGate) kept() string {
	if g.r.cfg.HoldReply == HoldSentence {
		return g.shown()
	}
	return ""
}

// add takes the reply's next piece, and shows what is ready.
func (g *replyGate) add(ctx context.Context, piece string) (ReplyVerdict, error) {
	g.text.WriteString(piece)
	switch g.r.cfg.HoldReply {
	case HoldNone:
		return g.release(ctx)
	case HoldSentence:
		// One at a time, so a bad second sentence doesn't hold up a good first
		// one that came in the same piece.
		for n := sentenceEnd(g.held()); n > 0; n = sentenceEnd(g.held()) {
			if v, err := g.show(ctx, n); err != nil || v.refuses() {
				return v, err
			}
		}
	}
	if g.held() == "" {
		return ReplyVerdict{}, nil
	}
	return g.r.checkReply(ctx, PartialReply{Step: g.step, Text: g.text.String()})
}

// pause is called when the model turns from text to something else. A sentence
// it was in the middle of goes no further for now.
func (g *replyGate) pause(ctx context.Context) (ReplyVerdict, error) {
	if g.r.cfg.HoldReply == HoldSentence {
		return g.release(ctx)
	}
	return ReplyVerdict{}, nil
}

// release shows everything held, if it passes.
func (g *replyGate) release(ctx context.Context) (ReplyVerdict, error) {
	return g.show(ctx, len(g.held()))
}

// show shows the first n bytes held, if they pass.
func (g *replyGate) show(ctx context.Context, n int) (ReplyVerdict, error) {
	if n == 0 {
		return ReplyVerdict{}, nil
	}
	ready := g.held()[:n]
	v, err := g.r.checkReply(ctx, PartialReply{Step: g.step, Text: g.text.String()[:g.passed+n], Ready: ready})
	if err != nil || v.refuses() {
		return v, err
	}
	if v.Rewrite != nil {
		ready = *v.Rewrite
		text := g.text.String()
		before, after := text[:g.passed], text[g.passed+n:]
		g.text = strings.Builder{}
		g.text.WriteString(before + ready + after)
		g.rewritten = true
	}
	g.passed += len(ready)
	if ready != "" {
		g.emit(Event{Kind: EventTextDelta, Step: g.step, Text: ready})
	}
	return ReplyVerdict{}, nil
}

// sentenceEnd returns where the first whole sentence in s ends, with the space
// after it, or zero when none has ended yet.
func sentenceEnd(s string) int {
	ended := false // the last character that isn't a closing quote or bracket ended a sentence
	for i, c := range s {
		switch {
		case c == '\n', ended && unicode.IsSpace(c):
			rest := strings.TrimLeftFunc(s[i:], unicode.IsSpace)
			return len(s) - len(rest)
		case strings.ContainsRune("。！？", c):
			return i + utf8.RuneLen(c)
		case strings.ContainsRune(".!?…", c):
			ended = true
		case strings.ContainsRune(`"')]}*_”’»`, c):
		default:
			ended = false
		}
	}
	return 0
}
