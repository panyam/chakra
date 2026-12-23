package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	agent "github.com/panyam/chakra"
)

// ErrClientMessageIDReused is the error Submit returns for a
// ClientMessageID that this session already ran with different input.
var ErrClientMessageIDReused = errors.New("host: client message id already used for a different message")

// LabelClientMessages is the run label where a session keeps its last
// client message ids, so a resend after a restart still runs no turn. The
// host owns it. A caller that writes its own run labels leaves it alone.
const LabelClientMessages = "client-messages"

// keepSent is how many client message ids a session remembers. A client
// resends only the messages it hasn't seen confirmed, which are the last few.
const keepSent = 16

// sentMessage is one client message id and what its Submit returned.
type sentMessage struct {
	ID        string `json:"id"`
	Hash      string `json:"h"`
	Steered   bool   `json:"s,omitempty"`
	Err       string `json:"e,omitempty"`
	Cancelled bool   `json:"c,omitempty"`

	// done closes when the first Submit returns. It is nil for a message
	// loaded from the store, which finished before the restart.
	done chan struct{}
}

func (m *sentMessage) result() (bool, error) {
	if m.Err == "" {
		return m.Steered, nil
	}
	return m.Steered, sentErr{msg: m.Err, cancelled: m.Cancelled}
}

// sentErr is a first Submit's error, given back to its resends. It matches
// ErrTurnCancelled when the first turn was cancelled, also after a restart.
type sentErr struct {
	msg       string
	cancelled bool
}

func (e sentErr) Error() string { return e.msg }
func (e sentErr) Unwrap() error {
	if e.cancelled {
		return ErrTurnCancelled
	}
	return nil
}

// sentMessages remembers which client message ids a session ran.
type sentMessages struct {
	mu    sync.Mutex
	byID  map[string]*sentMessage
	order []string // finished ids, oldest first, at most keepSent

	// persistMu keeps label writes in order, so an older list never
	// overwrites a newer one.
	persistMu sync.Mutex
}

// claim returns the entry for id. first is true when this call made it, and
// the caller runs the message and then calls finish.
func (s *sentMessages) claim(id, hash string) (m *sentMessage, first bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.byID[id]; ok {
		if m.Hash != hash {
			return nil, false, ErrClientMessageIDReused
		}
		return m, false, nil
	}
	if s.byID == nil {
		s.byID = map[string]*sentMessage{}
	}
	m = &sentMessage{ID: id, Hash: hash, done: make(chan struct{})}
	s.byID[id] = m
	return m, true, nil
}

// finish records the first Submit's result, wakes its resends, and returns
// the finished list to persist.
func (s *sentMessages) finish(m *sentMessage, steered bool, err error) []sentMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.Steered = steered
	if err != nil {
		m.Err = err.Error()
		m.Cancelled = errors.Is(err, ErrTurnCancelled)
	}
	close(m.done)
	s.order = append(s.order, m.ID)
	for len(s.order) > keepSent {
		delete(s.byID, s.order[0])
		s.order = s.order[1:]
	}
	return s.finishedLocked()
}

// steered returns what m's first run reported, or false while it runs.
func (s *sentMessages) steered(m *sentMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.Steered
}

func (s *sentMessages) finishedLocked() []sentMessage {
	out := make([]sentMessage, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, *s.byID[id])
	}
	return out
}

// restore replaces the finished ids with those a resumed run kept. Messages
// still running stay.
func (s *sentMessages) restore(label string) {
	var kept []sentMessage
	if label != "" && json.Unmarshal([]byte(label), &kept) != nil {
		kept = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		delete(s.byID, id)
	}
	s.order = nil
	if s.byID == nil {
		s.byID = map[string]*sentMessage{}
	}
	for i := range kept {
		m := kept[i]
		if _, running := s.byID[m.ID]; running || m.ID == "" {
			continue
		}
		s.byID[m.ID] = &m
		s.order = append(s.order, m.ID)
	}
	if extra := len(s.order) - keepSent; extra > 0 {
		for _, id := range s.order[:extra] {
			delete(s.byID, id)
		}
		s.order = slices.Clone(s.order[extra:])
	}
}

// messageHash covers what makes two Submits the same message.
func messageHash(input string, opts TurnOptions) string {
	h := sha256.New()
	h.Write([]byte(input))
	h.Write([]byte{0})
	if opts.ResponseSchema.Len() > 0 {
		h.Write(opts.ResponseSchema.Raw())
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// submitOnce runs Submit for a message with a ClientMessageID. The first
// call with an id runs it. A later call with the same id and input waits for
// the first to return, then returns what it returned. It runs no turn and
// emits no event.
func (a *App) submitOnce(ctx context.Context, input string, opts TurnOptions) (bool, error) {
	m, first, err := a.sent.claim(opts.ClientMessageID, messageHash(input, opts))
	if err != nil {
		return false, err
	}
	if !first {
		if m.done != nil {
			select {
			case <-m.done:
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		return m.result()
	}
	steered, err := a.submit(ctx, input, opts)
	a.persistSent(ctx, a.sent.finish(m, steered, err))
	return steered, err
}

// persistSent writes the finished ids to the run's labels, so they survive
// a restart. A session with no store or no run yet keeps them in memory only.
func (a *App) persistSent(ctx context.Context, list []sentMessage) {
	a.sent.persistMu.Lock()
	defer a.sent.persistMu.Unlock()
	runID := a.session.currentRunID()
	if a.session.store == nil || runID == "" {
		return
	}
	body, err := json.Marshal(list)
	if err != nil {
		return
	}
	_, err = a.session.store.SetRunLabels(context.WithoutCancel(ctx), agent.SetRunLabelsRequest{
		RunID: runID, Labels: map[string]string{LabelClientMessages: string(body)},
	})
	if err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: err.Error()})
	}
}
