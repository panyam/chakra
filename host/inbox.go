package host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
)

// inbox holds what came from outside and the model hasn't read (#736). Two
// kinds of thing wait in it.
//
//   - Events: from a server's stream, App.Deliver, a finished background
//     task, or a finished sub-agent. They are signals. The injection policy
//     merges a burst, orders by priority and applies the budget.
//   - Session messages, from App.DeliverMessage. Each is addressed to this
//     session, so none is merged or dropped.
//
// The model reads the inbox at the start of a turn. In a running turn it gets
// the urgent part before each call: messages, and events with priority
// "critical". What a turn read goes back if the turn is rolled back.
//
// Each kind has its own rule for starting a turn. An event needs a trigger,
// and a message needs a wake left (InboxConfig.MaxWakes). Both then run on
// one worker, through runOneTurn.
type inbox struct {
	cfg InboxConfig
	// events applies the hints. It has the events that are not rendered yet.
	events *agent.EventInjectionPolicy
	// source labels an event for the gates. False means it doesn't taint.
	source func(agent.IncomingEvent) (agent.ContentSource, bool)

	mu    sync.Mutex
	queue []inboxItem
	// reading are the ones the running turn took.
	reading []inboxItem
	// wakes counts the turns messages started since the user last spoke.
	wakes int
	// waking is set while a wake is on its way, so many messages share one.
	waking bool
	closed bool
}

// inboxItem is one thing the model will read.
type inboxItem struct {
	msg agent.Message
	// source is set for content the gates should know about.
	source *agent.ContentSource
	// urgent items reach a running turn. Others wait for the next one.
	urgent bool
	// wakes is set for an item that may start a turn by itself.
	wakes bool
}

func (b *inbox) maxWakes() int {
	if b.cfg.MaxWakes > 0 {
		return b.cfg.MaxWakes
	}
	return DefaultMaxWakes
}

func (b *inbox) add(it inboxItem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.queue = append(b.queue, it)
}

// take hands the running turn what it should read now. midTurn leaves out
// what isn't urgent.
func (b *inbox) take(midTurn bool) []inboxItem {
	drained := b.takeEvents(midTurn)
	b.mu.Lock()
	defer b.mu.Unlock()
	var out, later []inboxItem
	for _, it := range b.queue {
		if midTurn && !it.urgent {
			later = append(later, it)
			continue
		}
		out = append(out, it)
	}
	b.queue = later
	b.reading = append(b.reading, out...)
	for _, d := range drained {
		out = append(out, d.inboxItem)
		if !d.retained {
			b.reading = append(b.reading, d.inboxItem)
		}
	}
	return out
}

type drainedEvent struct {
	inboxItem
	// retained events come back at every turn's start anyway.
	retained bool
}

func (b *inbox) takeEvents(midTurn bool) []drainedEvent {
	drain := b.events.Drain
	if midTurn {
		drain = b.events.DrainCritical
	}
	var out []drainedEvent
	for _, inj := range drain() {
		it := inboxItem{
			msg:    agent.Message{Role: agent.RoleSystem, Text: inj.Text},
			urgent: inj.Priority == "critical",
		}
		if src, taints := b.source(inj.Event); taints {
			it.source = &src
			it.msg.ID = eventMessageID(src)
		}
		out = append(out, drainedEvent{it, inj.Retained})
	}
	return out
}

// settle ends the running turn's hold on what it took.
func (b *inbox) settle(kept bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !kept {
		b.queue = append(b.reading, b.queue...)
	}
	b.reading = nil
}

// userSpoke lets messages start turns again.
func (b *inbox) userSpoke() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wakes = 0
}

// startTurn reports whether the queue may start a turn now, and counts it.
func (b *inbox) startTurn() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.waking = false
	wakes := false
	for _, it := range b.queue {
		wakes = wakes || it.wakes
	}
	if !wakes || b.closed || b.cfg.Wait || b.wakes >= b.maxWakes() {
		return false
	}
	b.wakes++
	return true
}

// restore replaces the messages with what a run's log says about them. Events
// aren't part of a run, so the ones waiting remain.
func (b *inbox) restore(queue []inboxItem, wakes int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.queue {
		if !it.wakes {
			queue = append(queue, it)
		}
	}
	b.queue, b.reading, b.wakes = queue, nil, wakes
}

func (b *inbox) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
}

// wake asks the turn worker for a turn. The worker waits for a running turn,
// and does nothing if that turn read everything.
func (a *App) wake() {
	b := &a.inbox
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.waking || b.closed || b.cfg.Wait {
		return
	}
	b.waking = true
	// The worker's queue can be full of triggers' turns, and the caller may
	// hold turnMu, so the send can't be waited for.
	go a.queueTurn(turnInput{starter: agent.StarterSession, label: "session message"})
}

// queueTurn runs a turn nobody typed, after the ones queued before it.
func (a *App) queueTurn(in turnInput) {
	a.streams.turns.Send(func() {
		if a.streams.ctx.Err() == nil {
			// A turn's failure is on the event stream.
			_ = a.runTurns(a.streams.ctx, mintTurnID(), in)
		}
	})
}

// receive takes one event: into the inbox, and past the triggers, which may
// queue a turn for it.
func (a *App) receive(ev agent.IncomingEvent) {
	a.inbox.events.Ingest(ev)
	if firing := a.triggers.OnEvent(ev); firing != nil {
		a.queueTurn(triggeredTurn(firing))
	}
}

func triggeredTurn(f *agent.TriggerFiring) turnInput {
	return turnInput{starter: agent.StarterEvent, label: f.Binding.Label, text: f.Binding.Instructions}
}

// readInbox returns what the model reads now, and tells the gates about it.
func (a *App) readInbox(midTurn bool) []agent.Message {
	var out []agent.Message
	for _, it := range a.inbox.take(midTurn) {
		if it.source != nil {
			a.noteContent(*it.source)
		}
		out = append(out, it.msg)
	}
	return out
}

// noteContent tells the gates that content from outside is in the context.
func (a *App) noteContent(src agent.ContentSource) {
	if a.taint != nil {
		a.taint.Note(src.Tool)
	}
	if a.policy != nil {
		a.policy.NoteContent(src)
	}
}

// inboxAtStart puts the inbox into history before the turn's own input.
// Caller holds turnMu.
func (a *App) inboxAtStart() ContextStage {
	return ContextStage{Name: "events", Run: func(_ context.Context, msgs []agent.Message) []agent.Message {
		return append(msgs, a.readInbox(false)...)
	}}
}

// inboxMidTurn gives a running turn the urgent part before each model call. It
// is a session stage, so what it adds joins the turn's record and history.
func (a *App) inboxMidTurn() agent.StepStage {
	return agent.StepStage{
		Name:  "host.inbox",
		Scope: agent.ScopeSession,
		Run: func(_ context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			v.Messages = append(v.Messages, a.readInbox(true)...)
			return v, nil
		},
	}
}

// eventSource returns the function that labels events for the gates. A label
// in the spotlight config wins, under the event's name. A finished background
// task counts as its tool's output, and a sub-agent's result as an agent's.
// Any other event comes from a server the operator runs or from the program
// itself, and doesn't taint.
func (a *App) eventSource(labels map[string]agent.Provenance) func(agent.IncomingEvent) (agent.ContentSource, bool) {
	classify := a.classifyTool(labels)
	return func(ev agent.IncomingEvent) (agent.ContentSource, bool) {
		src := agent.ContentSource{Tool: ev.Name, Provenance: labels[ev.Name]}
		switch {
		case src.Provenance != "":
		case ev.Name == eventSubAgentCompleted:
			src.Provenance = agent.ProvenanceAgent
		case ev.Name == eventTaskCompleted:
			var d struct {
				Tool string `json:"tool"`
			}
			_ = ev.Data.Bind(&d)
			src.Tool = d.Tool
			src.Provenance = classify(agent.ToolCallInfo{Call: agent.ToolCall{Name: d.Tool}})
		}
		return src, src.Provenance == agent.ProvenanceWorld || src.Provenance == agent.ProvenanceAgent
	}
}

const (
	eventTaskCompleted     = "task.completed"
	eventSubAgentCompleted = "subagent.completed"
)

// eventMessagePrefix starts the id of an event's message that taints. The id
// also has the source, so a resumed run can tell the gates again.
const eventMessagePrefix = "event-"

func eventMessageID(src agent.ContentSource) string {
	return eventMessagePrefix + string(src.Provenance) + "-" + randomHex() + "-" + src.Tool
}

// sourceOf is the source a stored message's id says it came from.
func sourceOf(id string) (agent.ContentSource, bool) {
	if strings.HasPrefix(id, sessionMessagePrefix) {
		return sessionMessageSource, true
	}
	if rest, ok := strings.CutPrefix(id, eventMessagePrefix); ok {
		if p := strings.SplitN(rest, "-", 3); len(p) == 3 {
			return agent.ContentSource{Provenance: agent.Provenance(p[0]), Tool: p[2]}, true
		}
	}
	return agent.ContentSource{}, false
}

func randomHex() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
