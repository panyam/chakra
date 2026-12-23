package host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
)

// ErrTurnCancelled is the error a turn returns after CancelTurn ended it.
// Match it with errors.Is. The turn's end event is HostTurnCancelled.
var ErrTurnCancelled = errors.New("host: turn cancelled")

// errAppClosed ends a turn that is still running when its App closes.
var errAppClosed = errors.New("host: app closed")

// turnControl holds the id and the cancel func of the turn that is running.
// A turn holds turnMu from start to end, so anything that has to reach the
// running turn from another goroutine reads it here instead.
type turnControl struct {
	mu     sync.Mutex
	id     string
	cancel context.CancelCauseFunc
	closed bool
}

// start records turn id as running and returns the context the turn runs
// on. Cancelling it with a cause ends the turn.
func (t *turnControl) start(ctx context.Context, id string) context.Context {
	ctx, cancel := context.WithCancelCause(ctx)
	t.mu.Lock()
	t.id, t.cancel = id, cancel
	if t.closed {
		cancel(errAppClosed)
	}
	t.mu.Unlock()
	return ctx
}

// close cancels the running turn and every later one.
func (t *turnControl) close() {
	t.mu.Lock()
	t.closed = true
	if t.cancel != nil {
		t.cancel(errAppClosed)
	}
	t.mu.Unlock()
}

func (t *turnControl) stop() {
	t.mu.Lock()
	cancel := t.cancel
	t.id, t.cancel = "", nil
	t.mu.Unlock()
	if cancel != nil {
		cancel(nil)
	}
}

// current returns the running turn's id, or "" when no turn runs.
func (t *turnControl) current() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.id
}

// end cancels the running turn with cause. A non-empty id must match the
// running turn. It reports whether a turn was cancelled.
func (t *turnControl) end(id string, cause error) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel == nil || (id != "" && id != t.id) {
		return false
	}
	t.cancel(cause)
	return true
}

// CancelTurn ends the running turn the way cancelling its context would. The
// turn's work is rolled back, and its end event is HostTurnCancelled rather
// than HostTurnFailed. The turn returns an error that matches
// ErrTurnCancelled.
//
// turnID names the turn to stop (HostEvent.TurnID). If that turn has already
// ended, CancelTurn does nothing, so a stop the user pressed late can't end
// the turn after it. An empty turnID stops whatever turn is running. It
// reports whether it cancelled a turn. False with nothing running is not an
// error.
//
// Steers that arrived too late for the cancelled turn still run as the next
// turn, as they do after a failed one, because the user already saw them
// sent.
func (a *App) CancelTurn(turnID string) bool {
	return a.turns.end(turnID, ErrTurnCancelled)
}

// waitForServers waits up to turnWaitServers for servers still on their
// first connect. A server that becomes ready in time registers its tools
// from the ready-observer, and the turn's first model call lists them. It
// waits on the turn's context, so CancelTurn ends the wait too.
func (a *App) waitForServers(ctx context.Context) {
	if a.turnWaitServers <= 0 || a.servers.group == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, a.turnWaitServers)
	defer cancel()
	_ = a.servers.group.WaitSettled(ctx)
}

// mintTurnID makes an id for a turn the caller gave none.
func mintTurnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "turn-" + hex.EncodeToString(b[:])
}

// failTurn reports a turn that ended with err, and returns the error the
// turn should return. A turn that CancelTurn ended reports HostTurnCancelled
// and returns an error that matches ErrTurnCancelled.
func (a *App) failTurn(ctx context.Context, turnID string, err error) error {
	if errors.Is(context.Cause(ctx), ErrTurnCancelled) {
		if !errors.Is(err, ErrTurnCancelled) {
			err = fmt.Errorf("%w: %w", ErrTurnCancelled, err)
		}
		a.emit(HostEvent{Kind: HostTurnCancelled, Err: err.Error(), TurnID: turnID})
		return err
	}
	a.emit(HostEvent{Kind: HostTurnFailed, Err: err.Error(), TurnID: turnID})
	return err
}
