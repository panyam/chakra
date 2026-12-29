package host

import (
	"slices"
	"sync"

	agent "github.com/panyam/chakra"
)

// toolControl is the running turn's way to stop its tool calls. It knows
// which calls are running from the turn's own events, so it can say what an
// interrupt stopped. It is idle between turns and in team mode, since a Team
// takes no control channel.
type toolControl struct {
	mu   sync.Mutex
	turn string
	send chan agent.Control
	// ended closes when the turn does, so a send never waits for a Runner
	// that has stopped reading.
	ended chan struct{}
	// running holds the ids of calls that began, haven't finished, and
	// haven't been told to stop, in the order they began.
	running []string
}

func (c *toolControl) start(turn string) <-chan agent.Control {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turn, c.send, c.ended, c.running = turn, make(chan agent.Control, 1), make(chan struct{}), nil
	return c.send
}

func (c *toolControl) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.ended)
	c.turn, c.send, c.ended, c.running = "", nil, nil, nil
}

// observe follows one of the turn's events. Call it before the event goes
// out, so an observer that sees a tool-begin can interrupt that call.
func (c *toolControl) observe(e agent.Event) {
	if e.ToolCall == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch e.Kind {
	case agent.EventToolBegin:
		c.running = append(c.running, e.ToolCall.ID)
	case agent.EventToolEnd, agent.EventToolError, agent.EventToolDenied, agent.EventToolCancelled, agent.EventToolUnavailable:
		c.drop(e.ToolCall.ID)
	}
}

func (c *toolControl) drop(id string) {
	if i := slices.Index(c.running, id); i >= 0 {
		c.running = slices.Delete(c.running, i, i+1)
	}
}

func (c *toolControl) interrupt(turn string, ids []string) []string {
	c.mu.Lock()
	if c.send == nil || (turn != "" && turn != c.turn) {
		c.mu.Unlock()
		return nil
	}
	var stop []string
	for _, id := range slices.Clone(c.running) {
		if len(ids) == 0 || slices.Contains(ids, id) {
			stop = append(stop, id)
			c.drop(id)
		}
	}
	send, ended := c.send, c.ended
	c.mu.Unlock()
	for i, id := range stop {
		select {
		case send <- agent.Control{CallID: id}:
		case <-ended:
			return stop[:i]
		}
	}
	return stop
}

// InterruptCalls stops running tool calls without ending the turn, and
// returns the ids of the calls it told to stop. Each one fails fast, and its
// result goes back to the model as "cancelled by user". The transcript shows
// EventToolCancelled, which is not an error. The model then picks another
// tool, asks what to do, or answers without it.
//
// callIDs are ToolCall.ID values from tool-begin events. None means every
// call that is running. turnID names the turn they belong to
// (HostEvent.TurnID), so a press that arrives late can't stop the next turn's
// calls. An empty turnID means whichever turn is running.
//
// A call that has finished, was already told to stop, or belongs to a
// sub-agent is left out of the result. To stop a sub-agent's work, stop the
// call that started it.
//
// An empty result means nothing was left to stop, so a surface can go on to
// CancelTurn. That covers a model call with no tool running, a tool that
// ignored the first interrupt, no turn at all, and a team-mode turn.
//
// It is safe to call from any goroutine, including a signal handler.
func (a *App) InterruptCalls(turnID string, callIDs ...string) []string {
	return a.toolCtl.interrupt(turnID, callIDs)
}

// InterruptToolCalls stops every running tool call of the current turn, and
// reports whether it stopped any. It is InterruptCalls with no ids. A natural
// binding escalates: the first press stops the tools, and a press that
// returns false cancels the turn.
func (a *App) InterruptToolCalls() bool {
	return len(a.InterruptCalls("")) > 0
}
