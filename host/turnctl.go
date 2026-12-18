package host

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
)

// turnControl holds the id of the turn that is running. A turn holds turnMu
// from start to end, so anything that has to reach the running turn from
// another goroutine reads it here instead.
type turnControl struct {
	mu sync.Mutex
	id string
}

func (t *turnControl) start(id string) {
	t.mu.Lock()
	t.id = id
	t.mu.Unlock()
}

func (t *turnControl) stop() {
	t.mu.Lock()
	t.id = ""
	t.mu.Unlock()
}

// current returns the running turn's id, or "" when no turn runs.
func (t *turnControl) current() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.id
}

// mintTurnID makes an id for a turn the caller gave none.
func mintTurnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "turn-" + hex.EncodeToString(b[:])
}

// failTurn reports a turn that ended with err.
func (a *App) failTurn(turnID string, err error) {
	a.emit(HostEvent{Kind: HostTurnFailed, Err: err.Error(), TurnID: turnID})
}
