package agent

import (
	"context"
	"fmt"
	"slices"
)

// TurnStartHook runs once at the start of each turn, before the first model
// call (#408). It returns messages for the model to read on every step of
// that turn, such as notes recalled from memory for the user's question. The
// messages stay out of the record. TurnResult.Messages leaves them out, so a
// next turn gets a fresh recall and never the stale one.
//
// A StepStage runs before every model call. A hook that reads a store or
// calls a model would then do that work on every step, unless it caches. A
// TurnStartHook does it once. The host's transient ContextStages are the
// same idea one layer up. The Runner's hook serves a caller with no host,
// such as an eval. An error ends the turn before any model call.
type TurnStartHook struct {
	// Name says which hook failed, in the turn's error.
	Name string
	// Run returns the messages to show for this turn. Nil shows nothing.
	Run func(ctx context.Context, info TurnStartInfo) ([]Message, error)
}

// TurnStartInfo is what a TurnStartHook reads.
type TurnStartInfo struct {
	// History is what the turn was given. The user's new message is last when
	// Starter is StarterUser, unless the caller wove context in after it.
	// Hooks must not modify it.
	History []Message
	// MaxSteps is the turn's step cap, and negative when there is none.
	MaxSteps int
	// Starter is who started the turn. The Runner always sets it (see
	// TurnRequest.Starter).
	Starter TurnStarter
}

// TurnStarter says who or what started a turn.
type TurnStarter string

const (
	// StarterUser is a turn the user's own message started.
	StarterUser TurnStarter = "user"
	// StarterEvent is a turn the host started for an event, with no new
	// message from the user.
	StarterEvent TurnStarter = "event"
	// StarterSession is a turn a message from another session started.
	StarterSession TurnStarter = "session"
)

// starterOf works out who started a turn from its history, for a caller that
// didn't say. A user message that no assistant message follows is a new one.
func starterOf(history []Message) TurnStarter {
	for i := len(history) - 1; i >= 0; i-- {
		switch history[i].Role {
		case RoleUser:
			return StarterUser
		case RoleAssistant:
			return StarterEvent
		}
	}
	return StarterEvent
}

// runTurnStart runs hooks in order and returns their messages joined.
func runTurnStart(ctx context.Context, hooks []TurnStartHook, info TurnStartInfo) ([]Message, error) {
	var out []Message
	for _, h := range hooks {
		msgs, err := h.Run(ctx, info)
		if err != nil {
			return nil, fmt.Errorf("agent: turn start hook %q: %w", h.Name, err)
		}
		out = append(out, msgs...)
	}
	return out, nil
}

// turnStartStage shows msgs, from the turn's TurnStart hooks, at the front of
// every request. It is a request stage, so nothing it adds joins the record.
func turnStartStage(msgs []Message) StepStage {
	return StepStage{
		Name:  "agent.turn_start",
		Scope: ScopeRequest,
		Run: func(_ context.Context, _ StepInfo, v StepView) (StepView, error) {
			v.Messages = append(slices.Clone(msgs), v.Messages...)
			return v, nil
		},
	}
}
