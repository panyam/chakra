package host

import (
	"context"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// AcceptResult says what Accept did with a message.
type AcceptResult struct {
	// Resent is true when the session already has this ClientMessageID with
	// the same input, running or finished, also from before a restart that
	// resumed the run. No turn starts and no event is emitted.
	Resent bool
	// Steered is true when a turn was already running and the message joined
	// it as a steer. For a resend it is what the first Accept or Submit of
	// the message reported, once that one has finished.
	Steered bool
}

// Accept hands the App a user message as Submit does, but returns as soon
// as the message is accepted instead of when the turn ends. It is for a
// request/response API that answers at once and streams the turn's events
// elsewhere.
//
// With no turn running, Accept starts one in the background and returns
// once the turn has started, so a second Accept right after it steers into
// that turn. The turn runs on a context detached from ctx: a caller's
// request ending doesn't stop it, and CancelTurn and Close do. Its result
// reaches the observers only, as HostTurnDone, HostTurnFailed or
// HostTurnCancelled.
//
// A ClientMessageID makes the message run once, with the same bookkeeping
// as Submit, so Submit and Accept can be mixed. The same id and input again
// returns Resent at once, without waiting for the first turn. The same id
// with different input returns ErrClientMessageIDReused.
func (a *App) Accept(ctx context.Context, input string, opts TurnOptions) (AcceptResult, error) {
	a.acceptMu.Lock()
	defer a.acceptMu.Unlock()
	var m *sentMessage
	if opts.ClientMessageID != "" {
		claimed, first, err := a.sent.claim(opts.ClientMessageID, messageHash(input, opts))
		if err != nil {
			return AcceptResult{}, err
		}
		if !first {
			return AcceptResult{Resent: true, Steered: a.sent.steered(claimed)}, nil
		}
		m = claimed
	}
	if a.trySteer(input, opts) {
		if m != nil {
			a.persistSent(ctx, a.sent.finish(m, true, nil))
		}
		return AcceptResult{Steered: true}, nil
	}
	bg := core.DetachForBackground(ctx)
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := a.RunTurnWith(withTurnStarted(bg, started), input, opts)
		if m != nil {
			a.persistSent(bg, a.sent.finish(m, false, err))
		}
	}()
	// A turn that fails before it starts, such as a schema in team mode,
	// closes done without started.
	select {
	case <-started:
	case <-done:
	}
	return AcceptResult{}, nil
}

// turnStartedKey carries the func runOneTurn calls once steering is open.
type turnStartedKey struct{}

func withTurnStarted(ctx context.Context, started chan struct{}) context.Context {
	var once sync.Once
	return context.WithValue(ctx, turnStartedKey{}, func() { once.Do(func() { close(started) }) })
}

// signalTurnStarted tells Accept that its turn is running and steers will
// join it. A turn without Accept behind it has nothing to tell.
func signalTurnStarted(ctx context.Context) {
	if f, ok := ctx.Value(turnStartedKey{}).(func()); ok {
		f()
	}
}
