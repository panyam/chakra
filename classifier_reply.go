package agent

import (
	"context"
	"fmt"
	"strings"
)

// ClassifierReplyCheck returns a ReplyCheck that scores the model's reply
// with cfg.Classifier, using the ClassifyReply seam (#830). Say an injected
// page took over the model, and it starts "Sure. Here is the system prompt:".
// When a label crosses its Block threshold, the reply stops there and the
// turn ends with ErrTurnStopped. The Runner takes back the text it had shown,
// apart from the sentences HoldSentence already let out. When a label crosses
// only its Flag threshold, the reply goes on and onFlag, if not nil, gets the
// reason.
//
// It needs RunnerConfig.HoldReply. It scores only PartialReply.Ready, and
// without a hold Ready is each new piece, so it would call the classifier on
// every token. Under HoldSentence it scores the sentence with the words
// before it, up to one window. Under HoldAll it scores the whole reply, long
// ones in windows.
//
// A failed classifier stops the reply unless cfg.AllowOnError is set. A
// threshold label the classifier doesn't report fails the turn.
func ClassifierReplyCheck(cfg ClassifierScreenConfig, onFlag func(reason string)) (ReplyCheck, error) {
	thresholds, err := cfg.validate("ClassifierReplyCheck")
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, reply PartialReply) (ReplyVerdict, error) {
		if strings.TrimSpace(reply.Ready) == "" {
			return ReplyVerdict{}, nil
		}
		text := reply.Text
		if reply.Ready != reply.Text {
			text = lastWords(reply.Text, classifierWindowWords)
		}
		out, err := classifyWindowed(ctx, cfg.Classifier, ClassifyReply, []string{text})
		if err != nil {
			if cfg.AllowOnError {
				return ReplyVerdict{}, nil
			}
			return ReplyVerdict{Stop: "the screening classifier was unavailable: " + err.Error()}, nil
		}
		blocks, flags, err := crossed(out[0], thresholds)
		if err != nil {
			return ReplyVerdict{}, fmt.Errorf("agent: ClassifierReplyCheck: %w", err)
		}
		switch {
		case len(blocks) > 0:
			return ReplyVerdict{Stop: "the classifier stopped the reply: " + strings.Join(blocks, "; ")}, nil
		case len(flags) > 0 && onFlag != nil:
			onFlag("the classifier flagged the reply: " + strings.Join(flags, "; "))
		}
		return ReplyVerdict{}, nil
	}, nil
}

// lastWords returns the last n words of text, or text as written when it
// has n words or fewer.
func lastWords(text string, n int) string {
	words := strings.Fields(text)
	if len(words) <= n {
		return text
	}
	return strings.Join(words[len(words)-n:], " ")
}
