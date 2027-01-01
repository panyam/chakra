package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panyam/mcpkit/core"
)

const (
	defaultTranscriptWait = 5 * time.Second
	// sendErrorWait is how long a failed send waits for Recv to say why.
	sendErrorWait = time.Second
	// callerLeft answers a call that was still waiting when the call ended.
	callerLeft = "not run: the call ended first"
)

// RunRealtime runs one voice session over RunnerConfig.Realtime, until the
// caller hangs up, the server ends it, or ctx does.
//
// Tool calls take the same path as in a turn, so RunnerConfig.ToolMiddleware,
// a PolicyGate and an approval prompt work unchanged. A call waits while the
// caller is speaking, and until their words are transcribed. Say the model
// asks "shall I refund it?", and the caller's "no" is still being transcribed
// when the model calls the refund tool. The gate then decides with the "no" in
// front of it.
//
// Emit gets the session as turns. A turn starts with a message from the caller
// and ends with a reply that leaves no tool call open. Its TurnResult has the
// caller's messages too. TurnStart hooks run for each message from the caller,
// once its words are known, and they can't add messages for the model.
// MaxSteps caps the replies in one turn, and passing it ends the session with
// ErrMaxSteps.
//
// A speech-to-speech model runs its own loop, so settings that change what one
// model call sends, or judge an answer before it is given, have no effect here.
// RunRealtime refuses a config that has one of them.
//
// A call that is running when the session ends still finishes, and RunRealtime
// waits for it. Cancel ctx to stop it. A call that was still waiting doesn't
// run.
//
// The result is never nil once the session opened, even with an error.
func (r *Runner) RunRealtime(ctx context.Context, req RealtimeRequest) (*RealtimeResult, error) {
	if r.cfg.Realtime == nil {
		return nil, errors.New("agent: RunRealtime needs RunnerConfig.Realtime")
	}
	if req.Speaker == nil || req.Audio == nil {
		return nil, errors.New("agent: RunRealtime needs Audio and a Speaker")
	}
	if set := r.cfg.turnOnly(); len(set) > 0 {
		return nil, fmt.Errorf("agent: RunRealtime can't honor RunnerConfig.%s", strings.Join(set, ", "))
	}
	ctx = ShareTreeBudget(ctx, r.cfg.TreeBudget)
	instructions := r.cfg.Instructions
	if r.cfg.InstructionsFunc != nil {
		instructions = r.cfg.InstructionsFunc(ctx)
	}
	var tools []core.ToolDef
	if r.cfg.Tools != nil {
		var err error
		if tools, err = r.cfg.Tools.Tools(ctx); err != nil {
			return nil, fmt.Errorf("agent: listing tools: %w", err)
		}
	}

	// The connection has its own context. Tools run on ctx, so one that is
	// writing finishes when only the line dropped.
	connCtx, hangUp := context.WithCancel(ctx)
	defer hangUp()
	conn, err := r.cfg.Realtime.Open(connCtx, RealtimeConfig{Instructions: instructions, Tools: tools})
	if err != nil {
		return nil, fmt.Errorf("agent: opening the realtime session: %w", err)
	}
	defer conn.Close()

	s := &realtimeSession{
		r: r, ctx: ctx, conn: conn, req: req,
		tools: stepTools{offered: tools, listed: tools},
		ids:   messageIDs{turn: req.SessionID},
		items: map[string]*Message{},
		done:  make(chan callBatch),
	}
	if s.req.TranscriptWait <= 0 {
		s.req.TranscriptWait = defaultTranscriptWait
	}
	err = s.run(connCtx)
	hangUp()
	return s.finish(err)
}

// turnOnly lists the settings that only RunTurn can honor.
func (c RunnerConfig) turnOnly() []string {
	var set []string
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"Selector", c.Selector != nil},
		{"Generation", c.Generation != GenerationParams{}},
		{"Compactor", c.Compactor != nil},
		{"StepStages", len(c.StepStages) > 0},
		{"Interruptible", c.Interruptible},
		{"SignalPolicy", c.SignalPolicy != nil},
		{"ResponseSchema", c.ResponseSchema.Len() > 0},
		{"ResponseGuided", c.ResponseGuided != nil},
		{"TurnEnd", len(c.TurnEnd) > 0},
		{"ReplyChecks", len(c.ReplyChecks) > 0},
		{"HoldReply", c.HoldReply != HoldNone},
	} {
		if f.set {
			set = append(set, f.name)
		}
	}
	return set
}

// realtimeSession is the state of one RunRealtime. The run loop owns all of
// it but emitMu, which tool goroutines share.
type realtimeSession struct {
	r     *Runner
	ctx   context.Context
	conn  RealtimeConn
	req   RealtimeRequest
	tools stepTools
	ids   messageIDs

	emitMu sync.Mutex

	messages []*Message
	// items finds a caller's message by its item, for its words.
	items         map[string]*Message
	usage         Usage
	interruptions []Interruption

	// speaking is the caller, from the start of speech to its end. replyDue
	// is a reply that will start without our asking again.
	speaking, replyDue, replying bool
	// unheard lists the caller's messages whose words haven't arrived, oldest
	// first, and giveUp fires when the first has waited too long.
	unheard []heardItem
	giveUp  <-chan time.Time

	reply   *strings.Builder
	replyID string
	// cut is the reply the caller interrupted. Its late pieces are dropped.
	cut string

	waiting []callBatch
	running int
	done    chan callBatch
	// unread means the model has tool results it hasn't spoken about.
	unread bool

	turn *realtimeTurn

	sendErr  error
	sendFail <-chan time.Time
}

type heardItem struct {
	id  string
	msg *Message
	// known is set once the words arrived, or never will.
	known bool
}

// callBatch is one reply's tool calls, and later their results.
type callBatch struct {
	ctx     context.Context
	step    int
	from    *Message
	calls   []ToolCall
	ids     []string
	results []Message
	signals []Signal
	endTurn bool
}

type realtimeTurn struct {
	ctx      context.Context
	span     core.Span
	start    time.Time
	messages []*Message
	usage    Usage
	steps    int
	text     string
	finish   string
	// answered means the last reply left no call open.
	answered bool
}

func (s *realtimeSession) run(connCtx context.Context) error {
	type received struct {
		ev  RealtimeEvent
		err error
	}
	events := make(chan received)
	go func() {
		for {
			ev, err := s.conn.Recv()
			select {
			case events <- received{ev, err}:
			case <-connCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	left, micErr := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-connCtx.Done():
				return
			case chunk, ok := <-s.req.Audio:
				if !ok {
					close(left)
					return
				}
				if err := s.conn.AppendAudio(chunk); err != nil {
					micErr <- err
					return
				}
			}
		}
	}()

	for {
		var err error
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case <-left:
			return nil
		case err := <-micErr:
			s.sent(fmt.Errorf("sending audio: %w", err))
		case <-s.sendFail:
			return s.sendErr
		case <-s.giveUp:
			s.unheard[0].known = true
			err = s.readHeard()
		case b := <-s.done:
			s.finishCalls(b)
		case got := <-events:
			if errors.Is(got.err, io.EOF) {
				return nil
			}
			if got.err != nil {
				return fmt.Errorf("agent: realtime session: %w", got.err)
			}
			if s.req.Observe != nil {
				s.req.Observe(got.ev)
			}
			err = s.handle(got.ev)
		}
		if err != nil {
			return err
		}
		s.settle()
	}
}

func (s *realtimeSession) handle(ev RealtimeEvent) error {
	switch ev.Kind {
	case RealtimeSpeechStarted:
		s.speaking, s.replyDue = true, true
		if id, heard := s.req.Speaker.Stop(); id != "" {
			s.cut = id
			s.interruptions = append(s.interruptions, Interruption{ItemID: id, Heard: heard})
			s.sent(s.conn.Truncate(id, heard))
		}
	case RealtimeSpeechStopped:
		s.speaking, s.replyDue = false, true
		s.hearing(ev.ItemID)
	case RealtimeHeard:
		return s.heard(ev)
	case RealtimeReplyStarted:
		return s.startReply()
	case RealtimeReplyAudio:
		// A piece that was on its way when the caller interrupted isn't
		// played.
		if !s.speaking && ev.ItemID != s.cut {
			s.req.Speaker.Play(ev.ItemID, ev.Audio)
		}
	case RealtimeReplyText:
		if s.reply != nil {
			s.reply.WriteString(ev.Text)
			s.emit(Event{Kind: EventTextDelta, Step: s.turn.steps, Text: ev.Text, MessageID: s.replyID})
		}
	case RealtimeReplyDone:
		return s.finishReply(ev)
	}
	return nil
}

// hearing makes room for a message from the caller. The words come later, and
// the model may answer before them, so the message takes its place now.
func (s *realtimeSession) hearing(id string) {
	s.openTurn()
	s.turn.answered = false
	m := s.record(Message{ID: s.ids.next(), Role: RoleUser})
	s.items[id] = m
	s.unheard = append(s.unheard, heardItem{id: id, msg: m})
	if len(s.unheard) == 1 {
		s.giveUp = time.After(s.req.TranscriptWait)
	}
}

func (s *realtimeSession) heard(ev RealtimeEvent) error {
	if s.items[ev.ItemID] == nil {
		s.hearing(ev.ItemID)
	}
	// Words that come after we gave up still join the record.
	s.items[ev.ItemID].Text = ev.Text
	for i := range s.unheard {
		if s.unheard[i].id == ev.ItemID {
			s.unheard[i].known = true
		}
	}
	return s.readHeard()
}

// readHeard runs the TurnStart hooks for each message from the caller whose
// words are known, in the order the caller said them.
func (s *realtimeSession) readHeard() error {
	for len(s.unheard) > 0 && s.unheard[0].known {
		msg := s.unheard[0].msg
		s.unheard = s.unheard[1:]
		s.giveUp = nil
		if len(s.unheard) > 0 {
			s.giveUp = time.After(s.req.TranscriptWait)
		}
		history := flatten(s.messages[:slices.Index(s.messages, msg)+1])
		notes, err := runTurnStart(s.turn.ctx, s.r.cfg.TurnStart, TurnStartInfo{History: history, MaxSteps: s.r.cfg.MaxSteps, Starter: StarterUser})
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			return errors.New("agent: a turn start hook returned messages, and a realtime session can't show them to the model")
		}
	}
	return nil
}

func (s *realtimeSession) startReply() error {
	s.openTurn()
	s.replyDue, s.replying, s.turn.answered = false, true, false
	// The model has read every result sent before it began.
	s.unread = false
	if s.turn.steps >= s.r.cfg.MaxSteps {
		return fmt.Errorf("%w (%d replies in one turn)", ErrMaxSteps, s.r.cfg.MaxSteps)
	}
	if !treeBudgetFrom(s.ctx).consumeStep() {
		return fmt.Errorf("%w (aggregate across the agent tree)", ErrTreeBudget)
	}
	s.turn.steps++
	s.reply, s.replyID = &strings.Builder{}, s.ids.next()
	return nil
}

func (s *realtimeSession) finishReply(ev RealtimeEvent) error {
	if ev.Error != "" {
		return fmt.Errorf("agent: realtime reply: %s", ev.Error)
	}
	if s.reply == nil {
		return nil
	}
	s.replying = false
	text, id, step := s.reply.String(), s.replyID, s.turn.steps
	s.reply = nil
	if ev.Usage != nil {
		s.usage = s.usage.Add(*ev.Usage)
		s.turn.usage = s.turn.usage.Add(*ev.Usage)
		treeBudgetFrom(s.ctx).addTokens(ev.Usage.InputTokens + ev.Usage.OutputTokens)
	}
	s.emit(Event{Kind: EventStep, Step: step, Usage: ev.Usage, MessageID: id})
	calls := ev.ToolCalls
	if ev.Cancelled {
		calls = nil
	}
	if text != "" || len(calls) > 0 {
		m := s.record(Message{ID: id, Role: RoleAssistant, Text: text, ToolCalls: calls})
		if len(calls) > 0 {
			b := callBatch{ctx: s.turn.ctx, step: step, from: m, calls: calls}
			for range calls {
				b.ids = append(b.ids, s.ids.next())
			}
			s.waiting = append(s.waiting, b)
			return nil
		}
	}
	s.turn.text, s.turn.finish, s.turn.answered = text, "stop", true
	if ev.Cancelled {
		s.turn.finish = "interrupted"
	}
	return nil
}

// settle does whatever the last event made possible. It starts calls, asks
// for a reply to their results, or ends the turn.
func (s *realtimeSession) settle() {
	if !s.speaking && len(s.unheard) == 0 {
		for _, b := range s.waiting {
			s.running++
			go func() {
				b.results, b.signals, _, b.endTurn = s.r.dispatch(b.ctx, b.step, b.calls, b.ids, s.tools, s.emit, nil)
				s.done <- b
			}()
		}
		s.waiting = nil
	}
	if s.replying || s.running > 0 || len(s.waiting) > 0 || len(s.unheard) > 0 {
		return
	}
	if s.unread {
		if !s.replyDue && !s.speaking {
			s.unread, s.replyDue = false, true
			s.sent(s.conn.RequestReply())
		}
		return
	}
	if s.turn != nil && s.turn.answered {
		s.endTurn()
	}
}

// finishCalls records a batch's results and sends them to the model.
func (s *realtimeSession) finishCalls(b callBatch) {
	s.running--
	if n := len(b.results); n > 0 && len(b.signals) > 0 {
		// A signal note is a message of its own in a turn. Here the model
		// reads only results, so the note goes with the last one.
		for i := range b.signals {
			s.emit(Event{Kind: EventSignal, Step: b.step, Signal: &b.signals[i], MessageID: b.ids[n-1]})
		}
		b.results[n-1].Text += "\n\n" + renderSignals(b.signals)
	}
	s.answer(b)
	s.sent(s.conn.SendToolResults(b.results))
	if b.endTurn {
		s.turn.text, s.turn.finish, s.turn.answered = "", FinishToolEnd, true
		return
	}
	s.unread = true
}

// answer puts results right after the message that asked for them, where a
// provider expects them. The caller may have spoken since.
func (s *realtimeSession) answer(b callBatch) {
	msgs := make([]*Message, len(b.results))
	for i := range b.results {
		msgs[i] = &b.results[i]
	}
	insert := func(list []*Message) []*Message {
		return slices.Insert(list, slices.Index(list, b.from)+1, msgs...)
	}
	s.messages = insert(s.messages)
	s.turn.messages = insert(s.turn.messages)
}

func (s *realtimeSession) openTurn() {
	if s.turn != nil {
		return
	}
	ctx, span := s.r.cfg.TracerProvider.StartSpan(withTurnStore(s.ctx), "agent.turn")
	s.turn = &realtimeTurn{ctx: ctx, span: span, start: time.Now()}
	s.emit(Event{Kind: EventTurnBegin})
}

func (s *realtimeSession) endTurn() {
	t := s.turn
	s.turn = nil
	s.r.metrics.turnDone(s.ctx, t.steps, t.usage.InputTokens, t.usage.OutputTokens, t.finish, time.Since(t.start))
	t.span.SetAttribute("agent.steps", fmt.Sprint(t.steps))
	t.span.SetAttribute("agent.finish_reason", t.finish)
	t.span.End()
	s.emit(Event{Kind: EventTurnEnd, Result: &TurnResult{
		Text: t.text, Messages: flatten(t.messages), Usage: t.usage, Steps: t.steps, FinishReason: t.finish,
	}})
}

// finish waits for the calls that are still running and returns the session.
func (s *realtimeSession) finish(err error) (*RealtimeResult, error) {
	s.req.Speaker.Stop()
	for ; s.running > 0; s.running-- {
		s.answer(<-s.done)
	}
	for _, b := range s.waiting {
		for i, c := range b.calls {
			b.results = append(b.results, Message{ID: b.ids[i], Role: RoleTool, ToolCallID: c.ID, Text: callerLeft})
		}
		s.answer(b)
	}
	if s.reply != nil && s.reply.Len() > 0 {
		s.record(Message{ID: s.replyID, Role: RoleAssistant, Text: s.reply.String()})
	}
	if err != nil {
		if s.turn != nil {
			s.turn.span.RecordError(err)
			s.turn.span.End()
		}
		s.emit(Event{Kind: EventError, Error: err.Error()})
	} else if s.turn != nil {
		if !s.turn.answered {
			s.turn.finish = "hung_up"
		}
		s.endTurn()
	}
	return &RealtimeResult{Messages: flatten(s.messages), Usage: s.usage, Interruptions: s.interruptions}, err
}

func (s *realtimeSession) record(m Message) *Message {
	s.messages = append(s.messages, &m)
	s.turn.messages = append(s.turn.messages, &m)
	return &m
}

func (s *realtimeSession) emit(ev Event) {
	if s.req.Emit == nil {
		return
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.req.Emit(ev)
}

// sent notes a failed send. Recv usually says why soon after, and that is the
// better error, so the session waits for it a moment.
func (s *realtimeSession) sent(err error) {
	if err == nil || s.sendErr != nil {
		return
	}
	s.sendErr = fmt.Errorf("agent: realtime session: %w", err)
	s.sendFail = time.After(sendErrorWait)
}

func flatten(msgs []*Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		out[i] = *m
	}
	return out
}
