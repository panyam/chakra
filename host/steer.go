package host

import (
	"context"
	"strings"
	"sync"

	"github.com/panyam/chakra"
)

// steerQueue holds input a user sent while a turn was running. The turn's
// steer stage drains it before each model call, so the model reads the
// input in the same turn. Input that arrives after the turn's last call is
// handed back when the turn ends, and runs as the next turn.
type steerQueue struct {
	mu     sync.Mutex
	active bool
	queue  []steerMsg
}

// steerMsg is one queued steer. id is its ClientMessageID, and the steer's
// message gets it as its ID. Empty leaves the Runner to give it one.
type steerMsg struct {
	text, id string
}

func (q *steerQueue) begin() {
	q.mu.Lock()
	q.active = true
	q.mu.Unlock()
}

// offer queues input if a turn is running, and reports whether it did.
func (q *steerQueue) offer(input, id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.active {
		return false
	}
	q.queue = append(q.queue, steerMsg{input, id})
	return true
}

func (q *steerQueue) take() []steerMsg {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.queue
	q.queue = nil
	return out
}

// end marks the turn over and returns the input it never got to. Those
// steers run together as the next turn, under that turn's id, so their own
// ids are dropped.
func (q *steerQueue) end() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active = false
	out := make([]string, len(q.queue))
	for i, s := range q.queue {
		out[i] = s.text
	}
	q.queue = nil
	return out
}

// Submit hands the App a user message, and the surface doesn't need to know
// whether a turn is running. With no turn running it runs one, as
// RunTurnWith does with opts, and returns when it ends. While a turn runs it
// queues the message as a steer and returns at once with steered true. The
// model reads the steer before its next call in that turn, and the steer
// joins the turn's record. A steer that arrives after the turn's last model
// call runs as the next turn when this one ends, so nothing is dropped.
//
// A steer is announced as a HostUserInput event with Label "steer" when it
// is queued, so every surface can show it in place.
//
// A steer joins a turn that is already running, so of opts only
// ClientMessageID and By apply to it. Its user-input event has the running turn's
// TurnID.
//
// Team mode runs its own loop with no steer stage, so there a steer waits
// for the turn to end and runs as the next one.
//
// A message with a ClientMessageID runs once. Say a browser sends m1, loses
// the connection, and sends m1 again. The second Submit runs no turn. It
// waits for the first to return, then returns what the first returned. The
// session keeps its last 16 ids in a run label, so this holds after a
// restart that resumes the run. The same id with different input returns
// ErrClientMessageIDReused.
func (a *App) Submit(ctx context.Context, input string, opts TurnOptions) (steered bool, err error) {
	if opts.ClientMessageID != "" {
		return a.submitOnce(ctx, input, opts)
	}
	return a.submit(ctx, input, opts)
}

// submit is Submit without the once-only check.
func (a *App) submit(ctx context.Context, input string, opts TurnOptions) (steered bool, err error) {
	if a.trySteer(input, opts) {
		return true, nil
	}
	return false, a.RunTurnWith(ctx, input, opts)
}

// trySteer queues input into the running turn and announces it. It reports
// false when no turn is running.
func (a *App) trySteer(input string, opts TurnOptions) bool {
	if !a.steer.offer(input, opts.ClientMessageID) {
		return false
	}
	a.emit(HostEvent{Kind: HostUserInput, Message: input, Label: "steer",
		TurnID: a.turns.current(), ClientMessageID: opts.ClientMessageID, By: opts.By})
	return true
}

// steerStage drains queued steers into the turn's record before each model
// call. It is a session-scope stage because the user said the steer. So it
// belongs in history and the session store like the message that started
// the turn, not only in the view of one call.
func (a *App) steerStage() agent.StepStage {
	return agent.StepStage{
		Name:  "host.steer",
		Scope: agent.ScopeSession,
		Run: func(_ context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			for _, s := range a.steer.take() {
				v.Messages = append(v.Messages, agent.Message{ID: s.id, Role: agent.RoleUser, Text: s.text})
			}
			return v, nil
		},
	}
}

// joinSteers makes one message of steers that missed their turn.
func joinSteers(steers []string) string { return strings.Join(steers, "\n\n") }
