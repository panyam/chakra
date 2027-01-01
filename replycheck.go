package agent

import (
	"context"
	"errors"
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
}

// ReplyVerdict is a ReplyCheck's decision. The zero value lets the reply go
// on. A check that sets both Retry and Stop fails the turn.
type ReplyVerdict struct {
	// Retry stops the reply when not empty, and asks the model again in the
	// same turn. The text joins the turn as a note. The stopped reply does
	// not, so the note has to make sense to a model that can't see what it
	// said. The new call counts as a step. RunnerConfig.MaxReplyRetries
	// limits how many a turn gets.
	Retry string
	// AsUser sends the Retry note as a RoleUser message instead of a
	// RoleSystem one, for the chat templates that TurnEndVerdict.AsUser
	// describes. Ignored without Retry.
	AsUser bool
	// Stop stops the reply when not empty, and ends the turn. Run returns an
	// error wrapping ErrTurnStopped with Stop as the reason, and a partial
	// TurnResult without the stopped reply.
	Stop string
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
// stops the reply.
func (r *Runner) checkReply(ctx context.Context, reply PartialReply) (ReplyVerdict, error) {
	for _, check := range r.cfg.ReplyChecks {
		v, err := check(ctx, reply)
		if err != nil {
			return ReplyVerdict{}, err
		}
		if v.Retry != "" && v.Stop != "" {
			return ReplyVerdict{}, errors.New("verdict sets both Retry and Stop")
		}
		if v.refuses() {
			return v, nil
		}
	}
	return ReplyVerdict{}, nil
}
