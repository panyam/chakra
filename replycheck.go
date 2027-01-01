package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// ReplyCheck runs while the model replies, each time more text arrives
// (#24). It gets the text so far, and returns the zero verdict to let the
// reply go on. Any other verdict stops the reply there. The Runner closes the
// stream, so a provider that bills by the token stops billing, and drops any
// tool call the reply had started. An error fails the turn.
//
// Use it for a fault the text itself shows early, such as a phrase repeated
// without end. A TurnEndHook judges the finished answer instead, and
// ToolMiddleware judges a tool call.
//
// It runs on the turn's goroutine before the new text is shown, so a slow
// check slows the reply. One Runner can run several turns at once, so a check
// must be safe for concurrent use.
type ReplyCheck func(ctx context.Context, reply PartialReply) (ReplyVerdict, error)

// PartialReply is what a ReplyCheck judges.
type PartialReply struct {
	// Step is the model call that is replying, counting from one.
	Step int
	// Text is everything the reply has said so far, the newest piece last.
	// It leaves out the model's thinking and its tool calls.
	Text string
	// Ready is the end of Text that is shown if every check passes. Without
	// a hold that is the newest piece. Under RunnerConfig.HoldReply it is a
	// whole sentence or the whole reply, and it is empty while more text has
	// to come first. So a check that is slow, or that needs whole sentences,
	// can pass until Ready is set.
	Ready string
}

// ReplyVerdict is a ReplyCheck's decision. The zero value lets the reply go
// on. A check that sets two of Retry, Stop and Rewrite fails the turn.
type ReplyVerdict struct {
	// Retry stops the reply when not empty, and asks the model again in the
	// same turn. The text joins the turn as a note. The stopped reply does
	// not, apart from sentences that HoldSentence already let out. So the note
	// has to make sense to a model that can't see what it said. The new call counts as a step. RunnerConfig.MaxReplyRetries
	// limits how many a turn gets.
	Retry string
	// AsUser sends the Retry note as a RoleUser message instead of a
	// RoleSystem one, for the chat templates that TurnEndVerdict.AsUser
	// describes. Ignored without Retry.
	AsUser bool
	// Stop stops the reply when not empty, and ends the turn. Run returns an
	// error wrapping ErrTurnStopped with Stop as the reason, and a partial
	// TurnResult. The stopped reply is left out of it in the same way.
	Stop string
	// Rewrite, when not nil, replaces PartialReply.Ready and lets the reply go
	// on. An empty string drops that text. The checks after this one see the
	// new text, and so do the surfaces, the record and the model. It needs a
	// hold, because without one Ready can be half a word. So setting it while
	// Ready is empty, or with no RunnerConfig.HoldReply, fails the turn.
	Rewrite *string
}

func (v ReplyVerdict) refuses() bool { return v.Retry != "" || v.Stop != "" }

func (v ReplyVerdict) reason() string {
	if v.Stop != "" {
		return v.Stop
	}
	return v.Retry
}

// note is the message that a retry continues the turn with.
func (v ReplyVerdict) note(id string) Message {
	role := RoleSystem
	if v.AsUser {
		role = RoleUser
	}
	return Message{ID: id, Role: role, Text: v.Retry}
}

// checkReply runs the checks in order and returns the first verdict that
// stops the reply. When none does, its Rewrite is what the checks turned Ready
// into, or nil.
func (r *Runner) checkReply(ctx context.Context, reply PartialReply) (ReplyVerdict, error) {
	var rewrite *string
	for _, check := range r.cfg.ReplyChecks {
		v, err := check(ctx, reply)
		if err != nil {
			return ReplyVerdict{}, err
		}
		if v.Retry != "" && v.Stop != "" {
			return ReplyVerdict{}, errors.New("verdict sets both Retry and Stop")
		}
		if v.refuses() && v.Rewrite != nil {
			return ReplyVerdict{}, errors.New("verdict rewrites a reply it stops")
		}
		if v.refuses() {
			return v, nil
		}
		if v.Rewrite == nil {
			continue
		}
		if r.cfg.HoldReply == HoldNone {
			return ReplyVerdict{}, errors.New("verdict sets Rewrite, which needs RunnerConfig.HoldReply")
		}
		if reply.Ready == "" {
			return ReplyVerdict{}, errors.New("verdict sets Rewrite while no text is ready")
		}
		rewrite = v.Rewrite
		reply.Text = strings.TrimSuffix(reply.Text, reply.Ready) + *rewrite
		reply.Ready = *rewrite
		if reply.Ready == "" {
			break // nothing is left to show
		}
	}
	return ReplyVerdict{Rewrite: rewrite}, nil
}

// estimateUsage estimates a stopped call's tokens from the text that went each
// way, at CharTokenEstimator's ratio. Providers report usage last, so closing
// the stream loses it, and a token budget would count the call as free. It
// leaves out pictures and other media.
func estimateUsage(req ProviderRequest, resp *ProviderResponse) *Usage {
	in := append([]Message{{Text: req.Instructions}}, req.Messages...)
	if len(req.Tools) > 0 {
		if tools, err := json.Marshal(req.Tools); err == nil {
			in = append(in, Message{Text: string(tools)})
		}
	}
	est := CharTokenEstimator{}
	return &Usage{
		InputTokens:  est.Estimate(in),
		OutputTokens: est.Estimate([]Message{{Text: resp.Text, ToolCalls: resp.ToolCalls}, {Text: resp.Reasoning}}),
	}
}
