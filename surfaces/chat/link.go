package main

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

// link connects a bubbletea mode to its session. Calls run on goroutines of
// their own and answer with messages, so a slow server never holds up a
// keypress.
type link struct {
	ctx     context.Context
	s       *hostclient.Session
	surface linkSurface

	// sessions handles the session commands with --connect. next is the
	// session the user picked, set before the program quits.
	sessions *switcher
	next     *hostclient.Session

	// stopKey is --stop-key, or empty for the default.
	stopKey string

	mu   sync.Mutex
	mine map[string]bool // ids of the messages this terminal sent
}

// linkSurface draws events and leads to the running program.
type linkSurface interface {
	host.Observer
	program() *tea.Program
	// restart drops a half-drawn turn, because the events come again.
	restart()
	// shown has the tool results on the screen.
	shown() *results
}

// Messages from a link to its model.
type (
	// turnBeganMsg is a turn that started, from any client.
	turnBeganMsg struct{ id string }
	// userInputMsg is what somebody sent. mine is true for this terminal.
	userInputMsg struct {
		text        string
		by          string // the sender's label
		mine, steer bool
	}
	// turnDoneMsg ends the turn id. An empty id is the end of a command.
	turnDoneMsg struct{ id string }
	// statusMsg is the session's model, run and approval mode, for the status
	// line.
	statusMsg struct{ model, session, approval string }
	// noticeMsg is a line about the connection.
	noticeMsg string
	// resultMsg is a tool's whole result, for /show.
	resultMsg string
	// restartMsg says the session's events come again from the start.
	restartMsg struct{}
	// completedMsg is a completion of the input from.
	completedMsg struct{ from, to string }
)

func newLink(ctx context.Context, s *hostclient.Session, surface linkSurface) *link {
	return &link{ctx: ctx, s: s, surface: surface, mine: map[string]bool{}}
}

func (l *link) post(m tea.Msg) { l.surface.program().Send(m) }

// follow sends the session's events to the program until the link's context
// ends. It returns early when the server refuses the session.
func (l *link) follow() error {
	sizer := newTTYSizer()
	sizer.attach(l.s)
	l.refresh()
	return l.s.Events(l.ctx, hostclient.EventOptions{
		Event: func(ev host.HostEvent) {
			sizer.On(ev)
			// The result of this terminal's own command says what it changed.
			if ev.Kind != host.HostSessionUpdated || !l.isMine(ev.ClientMessageID) {
				l.surface.On(ev)
			}
			l.event(ev)
		},
		Reset: func() {
			l.surface.restart()
			l.post(restartMsg{})
		},
		Connection: func(c hostclient.ConnectionState) {
			if !c.Open {
				l.post(noticeMsg("connection lost, trying again: " + printable(c.Err.Error())))
			}
		},
	})
}

// own makes an id for something this terminal sends, so its event is known.
func (l *link) own() string {
	id := rand.Text()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.mine[id] = true
	return id
}

func (l *link) isMine(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mine[id]
}

func (l *link) event(ev host.HostEvent) {
	switch ev.Kind {
	case host.HostUserInput:
		l.post(turnBeganMsg{id: ev.TurnID})
		l.post(userInputMsg{text: printable(ev.Message), by: ev.By, mine: l.isMine(ev.ClientMessageID), steer: ev.Label == "steer"})
	case host.HostTriggerFired:
		l.post(turnBeganMsg{id: ev.TurnID})
	case host.HostTurnDone, host.HostTurnFailed, host.HostTurnCancelled:
		l.post(turnDoneMsg{id: ev.TurnID})
		l.refresh()
	case host.HostSessionChanged, host.HostSessionUpdated:
		l.refresh()
	}
	if m := askMessage(ev); m != nil {
		l.post(m)
	}
}

// refresh reads the session's status again. A failure leaves the old one on the
// screen, since the event stream reports a lost connection.
func (l *link) refresh() {
	go func() {
		if st, err := l.s.Status(l.ctx); err == nil {
			id := st.GetRunId()
			if l.sessions != nil {
				// The id that --session and /resume take. A server without a
				// store has no run id.
				id = l.s.ID()
			}
			l.post(statusMsg{model: st.GetModelLabel(), session: id, approval: st.GetApprovalMode()})
		}
	}()
}

// send submits a message and returns its id, which is also its turn's id. A
// message sent while a turn runs joins that turn.
func (l *link) send(text string) string {
	if l == nil {
		return ""
	}
	id := l.own()
	go func() {
		res, err := l.s.Submit(l.ctx, text, hostclient.SubmitOptions{MessageID: id})
		if l.ctx.Err() != nil || res.Steered {
			return
		}
		// The turn's last event says how it ended, and it comes on another
		// connection. With none, the server refused the message.
		time.Sleep(endGrace)
		l.post(turnRefusedMsg{id: id, err: err})
	}()
	return id
}

// turnRefusedMsg ends a turn that no event ended.
type turnRefusedMsg struct {
	id  string
	err error
}

// run dispatches a slash command. A result with a picker opens an overlay on
// top of the one that is open. Any other result closes them all.
func (l *link) run(line string) {
	if l == nil {
		return
	}
	if isShare(line) {
		go l.share()
		return
	}
	if isShow(line) {
		go l.show(line)
		return
	}
	if l.local(line) {
		go l.switchSession(line)
		return
	}
	go func() {
		res, err := l.s.DispatchWith(l.ctx, line, hostclient.DispatchOptions{MessageID: l.own()})
		switch {
		case errors.Is(err, host.ErrUnknownCommand):
			l.surface.On(host.HostEvent{Kind: host.HostTurnFailed, Err: "unknown command " + line})
		case err != nil:
			l.surface.On(host.HostEvent{Kind: host.HostTurnFailed, Err: err.Error()})
		case overlayFor(res) != nil:
			l.post(openOverlayMsg{ov: overlayFor(res)})
		default:
			l.post(closeOverlaysMsg{})
			l.surface.On(host.HostEvent{Kind: host.HostCommandResult, Command: res})
			if res.Quit {
				l.surface.program().Quit()
				return
			}
		}
		l.refresh()
		l.post(turnDoneMsg{})
	}()
}

// local reports whether line is a command that this terminal runs itself.
func (l *link) local(line string) bool {
	return l != nil && (isShare(line) || isShow(line) || l.sessions.owns(line))
}

func (l *link) show(line string) {
	if text, err := l.surface.shown().show(l.ctx, line); err != nil {
		l.post(noticeMsg("error: " + printable(err.Error())))
	} else {
		l.post(resultMsg(text))
	}
	l.post(turnDoneMsg{})
}

func (l *link) share() {
	if l.sessions == nil {
		l.post(noticeMsg(notShared))
	} else if links, err := l.s.Links(l.ctx); err != nil {
		l.post(noticeMsg("error: " + printable(err.Error())))
	} else {
		l.post(shareMsg{links})
	}
	l.post(turnDoneMsg{})
}

func (l *link) switchSession(line string) {
	res, err := l.sessions.run(l.ctx, line)
	switch {
	case err != nil:
		l.post(noticeMsg("error: " + printable(err.Error())))
	case res.next != nil:
		l.next = res.next
		l.surface.program().Quit()
		return
	case res.list != nil:
		l.post(openOverlayMsg{ov: l.sessions.overlay(res.list, false)})
	default:
		l.post(closeOverlaysMsg{})
		l.post(noticeMsg(res.message))
	}
	l.post(turnDoneMsg{})
}

// stop ends the turn, for every client. The turn's last event shows that it
// ended. It does nothing to a turn that is already over.
func (l *link) stop(turn string) {
	go func() {
		if _, err := l.s.Cancel(l.ctx, turn); err != nil && l.ctx.Err() == nil {
			l.post(noticeMsg("the turn couldn't be stopped: " + printable(err.Error())))
		}
	}()
}

// stopName is the key that stops a turn.
func (l *link) stopName() string {
	if l == nil || l.stopKey == "" {
		return defaultStopKey
	}
	return l.stopKey
}

func (l *link) answer(id int64, res core.ElicitationResult) error {
	return l.s.RespondToAsk(l.ctx, id, res, "")
}

// complete completes a slash command's name, or its argument, when only one
// fits.
func (l *link) complete(typed string) tea.Cmd {
	if l == nil || !strings.HasPrefix(typed, "/") {
		return nil
	}
	return func() tea.Msg {
		word, rest, hasArg := strings.Cut(typed, " ")
		name := strings.TrimPrefix(word, "/")
		if hasArg {
			var opts []string
			var err error
			if l.sessions.owns(typed) {
				opts = l.sessions.complete(l.ctx, strings.TrimSpace(rest))
			} else {
				opts, err = l.s.CompleteCommand(l.ctx, name, strings.TrimSpace(rest))
			}
			if err != nil || len(opts) != 1 {
				return nil
			}
			return completedMsg{from: typed, to: word + " " + opts[0]}
		}
		cmds, err := l.s.Commands(l.ctx)
		if err != nil {
			return nil
		}
		var fits []string
		for _, own := range []string{"share", "show"} {
			if strings.HasPrefix(own, name) {
				fits = append(fits, own)
			}
		}
		for _, c := range cmds {
			if strings.HasPrefix(c.GetName(), name) {
				fits = append(fits, c.GetName())
			}
		}
		if len(fits) != 1 {
			return nil
		}
		return completedMsg{from: typed, to: "/" + fits[0] + " "}
	}
}

// turnState is what a model knows about the session's work. running covers a
// turn from any client, and this terminal's slash command.
type turnState struct {
	running bool
	turn    string // the turn's id, empty while only a command runs
}

func (s *turnState) began(id string) { s.running, s.turn = true, id }

func (s *turnState) done(id string) {
	if id == s.turn || s.turn == "" {
		s.running, s.turn = false, ""
	}
}

// refused ends a turn that never ran, and returns why for the screen. It
// returns nothing for a turn that already ended.
func (s *turnState) refused(m turnRefusedMsg) string {
	if m.id != s.turn {
		return ""
	}
	s.done(m.id)
	if m.err == nil {
		return ""
	}
	return "error: " + printable(m.err.Error())
}

// printer prints lines to the scrollback in order. bubbletea runs each command
// on a goroutine of its own, so two tea.Println calls can swap.
type printer struct {
	busy  bool
	queue []string
}

// printedMsg says the last lines are out.
type printedMsg struct{}

func (p *printer) print(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	p.queue = append(p.queue, text)
	if p.busy {
		return nil
	}
	return p.next()
}

// next prints what has gathered. The model calls it on each printedMsg.
func (p *printer) next() tea.Cmd {
	p.busy = len(p.queue) > 0
	if !p.busy {
		return nil
	}
	text := strings.Join(p.queue, "\n")
	p.queue = nil
	return tea.Sequence(tea.Println(text), func() tea.Msg { return printedMsg{} })
}

// runLinked runs prog until it quits, or until the server refuses the session.
func runLinked(l *link, prog *tea.Program) error {
	refused := make(chan error, 1)
	go func() {
		if err := l.follow(); l.ctx.Err() == nil {
			refused <- err
			prog.Quit()
		}
	}()
	_, err := prog.Run()
	select {
	case r := <-refused:
		return r
	default:
		return err
	}
}
