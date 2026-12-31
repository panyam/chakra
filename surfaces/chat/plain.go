package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

// serveInProcess serves app to a client in this process, with no port. Every
// interactive mode talks to the client, so it works the same on a session that
// runs elsewhere. Call stop before closing the App.
func serveInProcess(app *host.App) (s *hostclient.Session, stop func()) {
	c, stop := hostclient.InProcess(server.Handler(app), hostclient.Options{By: clientLabel})
	return c.Session(""), stop
}

// plain is the line-based mode. One goroutine handles the session's events, the
// typed lines and Ctrl-C, so output never mixes.
type plain struct {
	s       *hostclient.Session
	out     io.Writer
	buf     *bytes.Buffer
	render  host.Observer
	results *results

	// pending is the id of the message this terminal sent, until its turn
	// ends. Lines wait meanwhile, so a piped script runs in order.
	pending string
	// running is the id of the turn that runs, whoever started it.
	running string
	command bool // a slash command runs
	mine    map[string]bool

	askID int64
	ask   *host.AskForm

	eof      bool
	ready    bool // the past events are shown
	prompted bool // the last thing on the screen is the "> " prompt
	quit     bool

	sessions *switcher
	next     *hostclient.Session // the user picked another session

	size func() (cols, rows int, ok bool)

	// done gets the end of each call, to run on the loop's goroutine.
	done chan func()
}

const (
	// settleTime is how long the replay of past events may pause before the
	// first prompt shows.
	settleTime = 50 * time.Millisecond
	// endGrace is how long a finished Submit waits for its turn's last event,
	// which comes on another connection.
	endGrace = 2 * time.Second
)

// runPlain runs the session in line mode until /quit or the end of in. A value
// on interrupt is a Ctrl-C.
func runPlain(ctx context.Context, s *hostclient.Session, in io.Reader, out io.Writer, color bool, interrupt <-chan os.Signal) error {
	_, err := plainLoop(ctx, s, nil, readLines(ctx, in), out, color, interrupt, localResults(s, color))
	return err
}

// localResults is for a session in this process, without pictures.
func localResults(s *hostclient.Session, color bool) *results {
	r := newResults(color)
	r.files = &fileLinks{s: s}
	return r
}

// readLines sends in's lines until it ends. One reader serves every session of
// a terminal, because a second one would lose what the first had read ahead.
func readLines(ctx context.Context, in io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

// plainLoop runs one session, and returns the next one when the user switches.
// sessions may be nil.
func plainLoop(ctx context.Context, s *hostclient.Session, sessions *switcher, lines <-chan string, out io.Writer, color bool, interrupt <-chan os.Signal, results *results) (*hostclient.Session, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &plain{s: s, sessions: sessions, out: out, buf: &bytes.Buffer{}, mine: map[string]bool{}, size: stdoutSize, done: make(chan func())}
	p.results = results
	if cols, _, ok := p.size(); ok {
		p.results.setWidth(cols)
	} else {
		p.results.pics.ready()
	}
	p.render = host.NewTerminalRendererColor(p.buf, color, host.WithToolResults(p.results.draw))

	events, ended := make(chan func()), make(chan error, 1)
	post := func(f func()) {
		select {
		case events <- f:
		case <-ctx.Done():
		}
	}
	sizer := newTTYSizer()
	sizer.attach(s)
	go func() {
		ended <- s.Events(ctx, hostclient.EventOptions{
			Event: func(ev host.HostEvent) {
				sizer.On(ev)
				post(func() { p.event(ctx, ev) })
			},
			Reset: func() { post(p.reset) },
			Connection: func(c hostclient.ConnectionState) {
				if !c.Open {
					post(func() { p.say("connection lost, trying again: " + printable(c.Err.Error())) })
				}
			},
		})
	}()

	settled := time.NewTimer(settleTime)
	for !p.quit {
		idle := p.ready && p.pending == "" && !p.command
		if p.eof && idle {
			return nil, nil
		}
		if idle && p.running == "" && p.ask == nil && !p.prompted {
			fmt.Fprint(p.out, "> ")
			p.prompted = true
		}
		var typed <-chan string
		if !p.eof && (idle || p.ask != nil) {
			typed = lines
		}
		select {
		case f := <-events:
			f()
			if !p.ready {
				settled.Reset(settleTime)
			}
		case <-settled.C:
			p.ready = true
		case f := <-p.done:
			f()
		case line, ok := <-typed:
			if ok {
				p.line(ctx, line)
				break
			}
			p.eof = true
			if p.ask != nil {
				p.answer(ctx, core.ElicitationResult{Action: "cancel"})
			}
		case <-interrupt:
			p.interrupt(ctx)
		case err := <-ended:
			return nil, err
		}
	}
	return p.next, nil
}

// show prints text, on a line of its own when the prompt is on the screen.
func (p *plain) show(text string) {
	if text == "" {
		return
	}
	if p.prompted {
		text, p.prompted = "\n"+text, false
	}
	io.WriteString(p.out, text)
}

func (p *plain) say(line string) { p.show(line + "\n") }

// draw prints an event the way the renderer writes it.
func (p *plain) draw(ev host.HostEvent) {
	p.render.On(ev)
	p.show(p.buf.String())
	p.buf.Reset()
}

func (p *plain) event(ctx context.Context, ev host.HostEvent) {
	switch ev.Kind {
	case host.HostUserInput:
		p.running = ev.TurnID
		if !p.mine[ev.ClientMessageID] {
			p.say("> " + printable(ev.Message) + from(ev.By))
		}
	case host.HostTriggerFired:
		p.running = ev.TurnID
	case host.HostTurnDone, host.HostTurnFailed, host.HostTurnCancelled:
		p.running, p.ask = "", nil
		if ev.TurnID == p.pending {
			p.pending = ""
		}
	case host.HostElicitRequest:
		if ev.Elicit != nil {
			p.openAsk(ctx, ev.AskID, *ev.Elicit)
		}
	case host.HostElicitResolved:
		switch {
		case p.ask != nil && ev.AskID == p.askID:
			p.ask = nil
			p.say("\n  " + verdict(ev.Action, ev.Approval, ev.By))
		case ev.AskID < 0:
			p.say("  " + verdict(ev.Action, ev.Approval, ev.By) + ": " + questionTitle(printable(ev.Message)))
		}
	case host.HostSessionUpdated:
		if p.mine[ev.ClientMessageID] {
			return // the command's result says it
		}
	}
	p.draw(ev)
}

func (p *plain) openAsk(ctx context.Context, id int64, req core.ElicitationRequest) {
	p.say("\n? " + printable(host.PlainQuestion(req.Message)))
	form, err := host.NewAskForm(req)
	if err != nil {
		p.say("  this terminal can't show the form: " + printable(err.Error()))
		return
	}
	p.ask, p.askID = form, id
	if p.eof {
		p.answer(ctx, core.ElicitationResult{Action: "cancel"})
		return
	}
	p.show(printable(form.Prompt()))
}

// reset runs when the session's events come again from the start.
func (p *plain) reset() {
	p.running, p.ask = "", nil
	p.results.reset()
	p.say("the session changed, showing it from the start")
}

// call runs f beside the loop, and then what f returns on the loop.
func (p *plain) call(ctx context.Context, f func() func()) {
	go func() {
		then := f()
		select {
		case p.done <- then:
		case <-ctx.Done():
		}
	}()
}

func (p *plain) line(ctx context.Context, line string) {
	p.prompted = false // the user's Enter ended the prompt's line
	line = strings.TrimSpace(line)
	switch {
	case p.ask != nil:
		res, done, problem := p.ask.Answer(line)
		if done {
			p.answer(ctx, res)
			return
		}
		if problem != "" {
			p.say("  (" + problem + ")")
		}
		p.show(printable(p.ask.Prompt()))
	case line == "":
	case isShare(line):
		p.command = true
		p.call(ctx, func() func() { return p.share(ctx) })
	case isShow(line):
		p.command = true
		p.call(ctx, func() func() {
			text, err := p.results.show(ctx, line)
			if err != nil {
				text = "error: " + printable(err.Error())
			}
			return func() {
				p.command = false
				p.say(text)
			}
		})
	case p.sessions.owns(line):
		p.command = true
		p.call(ctx, func() func() {
			res, err := p.sessions.run(ctx, line)
			return func() { p.switched(res, err) }
		})
	case strings.HasPrefix(line, "/"):
		p.command = true
		id := rand.Text()
		p.mine[id] = true
		p.call(ctx, func() func() {
			res, err := p.s.DispatchWith(ctx, line, hostclient.DispatchOptions{MessageID: id})
			return func() { p.commandDone(line, res, err) }
		})
	default:
		p.send(ctx, line)
	}
}

func (p *plain) answer(ctx context.Context, res core.ElicitationResult) {
	id := p.askID
	p.ask = nil
	p.call(ctx, func() func() {
		err := p.s.RespondToAsk(ctx, id, res, "")
		return func() {
			if err != nil {
				p.say("the answer wasn't used: " + printable(err.Error()))
			}
		}
	})
}

func (p *plain) switched(res switched, err error) {
	p.command = false
	switch {
	case err != nil:
		p.say("error: " + printable(err.Error()))
	case res.next != nil:
		p.next, p.quit = res.next, true
	case res.list != nil:
		p.show(p.sessions.text(res.list))
	default:
		p.say(res.message)
	}
}

func (p *plain) share(ctx context.Context) func() {
	text := notShared
	if p.sessions != nil {
		links, err := p.s.Links(ctx)
		if err != nil {
			text = "error: " + printable(err.Error())
		} else {
			cols, rows, _ := p.size()
			text = shareText(links, cols, rows)
		}
	}
	return func() {
		p.command = false
		p.say(text)
	}
}

func (p *plain) commandDone(line string, res host.CmdResult, err error) {
	p.command = false
	switch {
	case errors.Is(err, host.ErrUnknownCommand):
		p.draw(host.HostEvent{Kind: host.HostTurnFailed, Err: fmt.Sprintf("unknown command %q (try /tools, /provider, /session, /quit)", line)})
	case err != nil:
		p.draw(host.HostEvent{Kind: host.HostTurnFailed, Err: err.Error()})
	default:
		p.draw(host.HostEvent{Kind: host.HostCommandResult, Command: res})
		p.quit = res.Quit
	}
}

func (p *plain) send(ctx context.Context, text string) {
	id := rand.Text()
	p.pending, p.mine[id] = id, true
	p.call(ctx, func() func() {
		res, err := p.s.Submit(ctx, text, hostclient.SubmitOptions{MessageID: id})
		return func() {
			switch {
			case p.pending != id:
			case res.Steered:
				p.pending = ""
			default:
				// The turn is over, and its last event may still be on the way.
				// With none, the server refused the message.
				p.call(ctx, func() func() {
					time.Sleep(endGrace)
					return func() {
						if p.pending != id {
							return
						}
						p.pending = ""
						if err != nil {
							p.draw(host.HostEvent{Kind: host.HostTurnFailed, Err: err.Error()})
						}
					}
				})
			}
		}
	})
}

// interrupt is Ctrl-C. The first press stops the running tool calls, and the
// model sees that they were cancelled and goes on. With no call to stop, it
// cancels the turn.
func (p *plain) interrupt(ctx context.Context) {
	turn := p.running
	if turn == "" && p.pending == "" {
		p.say("nothing to interrupt; /quit exits")
		return
	}
	p.call(ctx, func() func() {
		calls, err := p.s.InterruptCalls(ctx, turn)
		if err == nil && len(calls) == 0 {
			_, err = p.s.Cancel(ctx, turn)
		}
		return func() {
			switch {
			case err != nil:
				p.say("the interrupt failed: " + printable(err.Error()))
			case len(calls) > 0:
				p.say("^C interrupting tool call; Ctrl-C again to abort the turn.")
			}
		}
	})
}
