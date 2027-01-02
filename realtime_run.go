package agent

import (
	"cmp"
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
	// siblingWait is how long a result waits for the other calls of its reply
	// before the model speaks about it. Two quick lookups then get one answer.
	siblingWait = 500 * time.Millisecond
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
// and ends with a reply that leaves no tool call open. Replies arrive faster
// than they play, and the caller can still cut in on the last one. So the turn
// ends when they speak again or the session is over. Its TurnResult has the
// caller's messages too. TurnStart hooks run for each message from the caller,
// once its words are known, and they can't add messages for the model.
// MaxSteps caps the replies since the caller last spoke, and passing it ends
// the session with ErrMaxSteps.
//
// A speech-to-speech model runs its own loop, so settings that change what one
// model call sends, or judge an answer before it is given, have no effect here.
// RunRealtime refuses a config that has one of them.
//
// Each result goes to the model as soon as its tool is done. RealtimeTools says
// when the model speaks about it, and which calls stop when the caller speaks.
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
	for name, t := range r.cfg.RealtimeTools {
		if !slices.Contains([]ResultTiming{ResultWhenIdle, ResultInterrupt, ResultSilent}, t.Result) {
			return nil, fmt.Errorf("agent: RunnerConfig.RealtimeTools[%q] has an unknown Result %q", name, t.Result)
		}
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
		items: map[string]*Message{}, dropped: map[string]bool{},
		done:    make(chan callDone),
		cancels: &callCancels{cancels: map[string]context.CancelFunc{}},
		stopped: map[string]bool{},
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

	// reply is the one the model is giving now. unsettled has it too, and
	// each earlier one that may still be playing.
	reply     *spokenReply
	unsettled []*spokenReply
	// dropped has the items of cut replies, whose late pieces aren't played.
	dropped map[string]bool

	waiting []*callBatch
	// calls are the running ones. cancels can stop one, and stopped has the
	// ones that the caller's speech did stop.
	calls   []ToolCall
	running int
	done    chan callDone
	cancels *callCancels
	stopped map[string]bool
	// unread means the model has tool results it hasn't spoken about. ready
	// means it shouldn't wait for more of them, and siblings fires when it has
	// waited long enough.
	unread, ready bool
	siblings      <-chan time.Time
	// urgent means an unread result should cut the model off. quiet means the
	// model has a result that it needn't speak about.
	urgent, quiet bool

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

// callBatch is one reply's tool calls. results has nil for one that still
// runs, and left counts those.
type callBatch struct {
	ctx     context.Context
	step    int
	from    *Message
	calls   []ToolCall
	ids     []string
	results []*Message
	left    int
	endTurn bool
}

// callDone is the result of the i-th call of a batch.
type callDone struct {
	batch   *callBatch
	i       int
	result  Message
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
	// inARow counts the replies since the caller last spoke.
	inARow int
	// said is the last reply with words since the caller spoke.
	said *Message
	// last is the reply that answered the caller, and finish overrides how
	// the turn ended.
	last   *Message
	finish string
	// answered means the last reply left no call open, and answeredAt when
	// that was so.
	answered   bool
	answeredAt time.Time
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
		case <-s.siblings:
			s.siblings, s.ready = nil, true
		case d := <-s.done:
			s.finishCall(d)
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
		s.interruptions = append(s.interruptions, s.silence()...)
		for _, c := range s.calls {
			if s.r.cfg.RealtimeTools[c.Name].StopOnSpeech {
				s.stopped[c.ID] = true
				s.cancels.cancel(c.ID)
			}
		}
	case RealtimeSpeechStopped:
		s.speaking, s.replyDue = false, true
		// The server starts its reply now, and it has read every result so far.
		s.readAll()
		s.hearing(ev.ItemID)
	case RealtimeHeard:
		return s.heard(ev)
	case RealtimeReplyStarted:
		return s.startReply()
	case RealtimeReplyAudio:
		// A piece that was on its way when the caller interrupted isn't
		// played.
		if s.dropped[ev.ItemID] {
			break
		}
		if s.reply != nil {
			it := s.reply.item(ev.ItemID)
			it.audio = true
			if s.reply.cut {
				s.drop(s.reply)
				break
			}
			it.played = true
		}
		s.req.Speaker.Play(ev.ItemID, ev.Audio)
	case RealtimeReplyText:
		if s.reply != nil && !s.reply.cut {
			s.reply.item(ev.ItemID).text.WriteString(ev.Text)
			s.emit(Event{Kind: EventTextDelta, Step: s.turn.steps, Text: ev.Text, MessageID: s.reply.id})
		}
	case RealtimeReplyDone:
		return s.finishReply(ev)
	}
	return nil
}

// silence stops the Speaker and settles what was heard.
func (s *realtimeSession) silence() []Interruption {
	stopped := s.req.Speaker.Stop()
	replies := s.unsettled
	s.settleSpeech(stopped)
	for _, p := range replies {
		if p.cut {
			s.drop(p)
		}
	}
	return stopped
}

func (s *realtimeSession) drop(p *spokenReply) {
	for _, it := range p.items {
		s.dropped[it.id] = true
	}
}

// hearing makes room for a message from the caller. The words come later, and
// the model may answer before them, so the message takes its place now.
func (s *realtimeSession) hearing(id string) {
	s.openTurn()
	s.turn.answered, s.turn.inARow, s.turn.said = false, 0, nil
	m := s.record(&Message{ID: s.ids.next(), Role: RoleUser})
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
	if s.turn.inARow >= s.r.cfg.MaxSteps {
		return fmt.Errorf("%w (%d replies to one message)", ErrMaxSteps, s.r.cfg.MaxSteps)
	}
	if !treeBudgetFrom(s.ctx).consumeStep() {
		return fmt.Errorf("%w (aggregate across the agent tree)", ErrTreeBudget)
	}
	s.turn.steps++
	s.turn.inARow++
	// A reply that starts while the caller speaks is never heard.
	s.reply = &spokenReply{id: s.ids.next(), cut: s.speaking}
	if !s.speaking {
		s.unsettled = append(s.unsettled, s.reply)
	}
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
	reply, step := s.reply, s.turn.steps
	s.reply = nil
	if reply.cut {
		// What came after the cut, nobody heard.
		for _, it := range reply.items {
			s.tell(it, 0)
		}
	}
	if ev.Usage != nil {
		s.usage = s.usage.Add(*ev.Usage)
		s.turn.usage = s.turn.usage.Add(*ev.Usage)
		treeBudgetFrom(s.ctx).addTokens(ev.Usage.InputTokens + ev.Usage.OutputTokens)
	}
	s.emit(Event{Kind: EventStep, Step: step, Usage: ev.Usage, MessageID: reply.id})
	calls := ev.ToolCalls
	if ev.Cancelled {
		calls = nil
	}
	m := &Message{ID: reply.id, Role: RoleAssistant, Text: reply.text(), ToolCalls: calls, Interrupted: reply.cut || ev.Cancelled}
	if reply.cut {
		m.Text = strings.TrimSpace(m.Text)
	}
	if m.Text != "" || len(calls) > 0 {
		reply.msg = s.record(m)
		if m.Text != "" {
			s.turn.said = m
		}
		if len(calls) > 0 {
			b := &callBatch{ctx: s.turn.ctx, step: step, from: m, calls: calls, results: make([]*Message, len(calls)), left: len(calls)}
			for range calls {
				b.ids = append(b.ids, s.ids.next())
			}
			s.waiting = append(s.waiting, b)
			return nil
		}
	}
	s.answered(m, "")
	return nil
}

// settle does whatever the last event made possible. It starts calls, asks
// for a reply to their results, or ends the turn.
func (s *realtimeSession) settle() {
	if !s.speaking && len(s.unheard) == 0 {
		for _, b := range s.waiting {
			s.running += len(b.calls)
			s.calls = append(s.calls, b.calls...)
			go s.r.dispatch(b.ctx, b.step, b.calls, b.ids, s.tools, s.emit, s.cancels, func(i int, result Message, signals []Signal, endTurn bool) {
				s.done <- callDone{b, i, result, signals, endTurn}
			})
		}
		s.waiting = nil
	}
	if s.urgent && !s.speaking && !s.replyDue {
		s.urgent = false
		if s.replying {
			s.sent(s.conn.CancelReply())
		}
		s.silence()
	}
	if s.replying || len(s.waiting) > 0 || len(s.unheard) > 0 {
		return
	}
	if s.unread {
		if s.ready && !s.replyDue && !s.speaking {
			s.readAll()
			s.replyDue = true
			s.sent(s.conn.RequestReply())
		}
		return
	}
	if s.running > 0 {
		return
	}
	if s.quiet && !s.replyDue && !s.speaking {
		s.quiet = false
		if said := s.turn.said; s.turn.answered {
			// It came after the answer.
		} else if said != nil && said.Text != "" {
			s.answered(said, "")
		} else {
			// The caller is still waiting for an answer.
			s.replyDue = true
			s.sent(s.conn.RequestReply())
			return
		}
	}
	// The caller can still cut in on what is playing.
	if s.turn != nil && s.turn.answered && !slices.ContainsFunc(s.unsettled, (*spokenReply).audible) {
		s.endTurn()
	}
}

// answered marks the turn as done with the caller's message. by is the reply
// that did it, if one did.
func (s *realtimeSession) answered(by *Message, finish string) {
	s.turn.last, s.turn.finish, s.turn.answered, s.turn.answeredAt = by, finish, true, time.Now()
}

// readAll notes that the model's next reply has read every result so far.
func (s *realtimeSession) readAll() {
	s.unread, s.ready, s.siblings, s.urgent, s.quiet = false, false, nil, false, false
}

// finishCall records a result and sends it to the model, without waiting for
// the other calls of the same reply.
func (s *realtimeSession) finishCall(d callDone) {
	b := d.batch
	if len(d.signals) > 0 {
		// A signal note is a message of its own in a turn. Here the model
		// reads only results, so the note goes with this one.
		for i := range d.signals {
			s.emit(Event{Kind: EventSignal, Step: b.step, Signal: &d.signals[i], MessageID: b.ids[d.i]})
		}
		d.result.Text += "\n\n" + renderSignals(d.signals)
	}
	s.answer(b, d.i, &d.result)
	s.sent(s.conn.SendToolResults([]Message{d.result}))
	if b.endTurn = b.endTurn || d.endTurn; b.endTurn {
		s.readAll()
		if b.left == 0 {
			s.answered(nil, FinishToolEnd)
		}
		return
	}
	timing := s.r.cfg.RealtimeTools[b.calls[d.i].Name].Result
	if s.stopped[b.calls[d.i].ID] {
		// The caller moved on, so there is nothing to say about it.
		timing = ResultSilent
	}
	switch timing {
	case ResultSilent:
		s.quiet = true
	case ResultInterrupt:
		s.unread, s.ready, s.urgent = true, true, true
	default:
		s.unread = true
	}
	if !s.unread {
		return
	}
	if b.left == 0 {
		s.ready = true
	} else if s.siblings == nil {
		s.siblings = time.After(siblingWait)
	}
}

// answer puts a result after the message that asked for it, in the order of
// the calls, where a provider expects it. The caller may have spoken since.
func (s *realtimeSession) answer(b *callBatch, i int, result *Message) {
	after := b.from
	for _, r := range b.results[:i] {
		after = cmp.Or(r, after)
	}
	b.results[i] = result
	b.left--
	s.running--
	s.calls = slices.DeleteFunc(s.calls, func(c ToolCall) bool { return c.ID == result.ToolCallID })
	s.messages = slices.Insert(s.messages, slices.Index(s.messages, after)+1, result)
	s.turn.messages = slices.Insert(s.turn.messages, slices.Index(s.turn.messages, after)+1, result)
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
	s.turn, s.unsettled = nil, nil
	text := ""
	if t.last != nil {
		text = t.last.Text
		if t.finish == "" && t.last.Interrupted {
			t.finish = "interrupted"
		}
	}
	t.finish = cmp.Or(t.finish, "stop")
	// The time until the caller spoke again isn't the agent's.
	took := time.Since(t.start)
	if t.answered {
		took = t.answeredAt.Sub(t.start)
	}
	s.r.metrics.turnDone(s.ctx, t.steps, t.usage.InputTokens, t.usage.OutputTokens, t.finish, took)
	t.span.SetAttribute("agent.steps", fmt.Sprint(t.steps))
	t.span.SetAttribute("agent.finish_reason", t.finish)
	t.span.End()
	s.emit(Event{Kind: EventTurnEnd, Result: &TurnResult{
		Text: text, Messages: flatten(t.messages), Usage: t.usage, Steps: t.steps, FinishReason: t.finish,
	}})
}

// finish waits for the calls that are still running and returns the session.
func (s *realtimeSession) finish(err error) (*RealtimeResult, error) {
	if s.reply != nil {
		// Without a message, its words so far would be lost.
		if m := (&Message{ID: s.reply.id, Role: RoleAssistant, Text: s.reply.text()}); m.Text != "" {
			s.reply.msg = s.record(m)
		}
	}
	cut := len(s.silence()) > 0
	for s.running > 0 {
		d := <-s.done
		s.answer(d.batch, d.i, &d.result)
	}
	for _, b := range s.waiting {
		s.running += len(b.calls)
		for i, c := range b.calls {
			s.answer(b, i, &Message{ID: b.ids[i], Role: RoleTool, ToolCallID: c.ID, Text: callerLeft})
		}
	}
	if err != nil {
		if s.turn != nil {
			s.turn.span.RecordError(err)
			s.turn.span.End()
		}
		s.emit(Event{Kind: EventError, Error: err.Error()})
	} else if s.turn != nil {
		if !s.turn.answered || cut {
			s.turn.finish = "hung_up"
		}
		s.endTurn()
	}
	return &RealtimeResult{Messages: flatten(s.messages), Usage: s.usage, Interruptions: s.interruptions}, err
}

func (s *realtimeSession) record(m *Message) *Message {
	s.messages = append(s.messages, m)
	s.turn.messages = append(s.turn.messages, m)
	return m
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
