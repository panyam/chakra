package main

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// askMsg and askGoneMsg follow the session's asks: one is waiting, or one no
// longer is. An askGoneMsg without by means the turn ended with the ask open.
type (
	askMsg struct {
		id  int64
		req core.ElicitationRequest
	}
	askGoneMsg struct {
		id int64
		by string
	}
	askFailedMsg struct{ err error }
)

// askMessage is what an event says about the session's asks, or nil.
func askMessage(ev host.HostEvent) tea.Msg {
	switch ev.Kind {
	case host.HostElicitRequest:
		if ev.Elicit != nil {
			return askMsg{id: ev.AskID, req: *ev.Elicit}
		}
	case host.HostElicitResolved:
		return askGoneMsg{id: ev.AskID, by: ev.By}
	case host.HostTurnDone, host.HostTurnFailed, host.HostTurnCancelled:
		return askGoneMsg{}
	}
	return nil
}

// answeredBy is how this terminal signs its answers. Every client sees it.
const answeredBy = "terminal"

// surfaceAnswers is the ElicitationUI of the bubbletea modes. bubbletea reads
// the keyboard, so the App must not read it too (#66). This one waits, and the
// answer comes through RespondToAsk.
func surfaceAnswers(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}

// followAsks sends the session's asks to the program until ctx ends.
func followAsks(ctx context.Context, app *host.App, prog *tea.Program) {
	for ev := range app.Subscribe(ctx) {
		if m := askMessage(ev); m != nil {
			prog.Send(m)
		}
	}
}

// askPanel is the ask that waits for an answer, and both bubbletea modes embed
// one. While it is open it has the keyboard, with an input line of its own, so
// a message the user was typing is still there afterwards. The request's text
// goes to the transcript, because a long diff doesn't fit above the input.
type askPanel struct {
	open    *openAsk
	respond func(id int64, res core.ElicitationResult) error
}

type openAsk struct {
	id      int64
	title   string
	form    *host.AskForm
	input   textinput.Model
	problem string
}

// asking reports whether an ask has the keyboard.
func (p *askPanel) asking() bool { return p.open != nil }

// show opens an ask and returns its text for the transcript. A form that can't
// be read gets no panel, and the text says so. Another client may still
// answer it.
func (p *askPanel) show(m askMsg) string {
	text := printable(m.req.Message)
	form, err := host.NewAskForm(m.req)
	if err != nil {
		return "? " + text + "\n  this terminal can't show the form: " + printable(err.Error())
	}
	in := textinput.New()
	in.Prompt = ""
	in.Focus()
	p.open = &openAsk{id: m.id, title: firstLine(text), form: form, input: in}
	return "? " + text
}

// gone closes the ask that m is about, and returns a line for the transcript
// when somebody else answered it.
func (p *askPanel) gone(m askGoneMsg) string {
	if p.open == nil || (m.by != "" && m.id != p.open.id) {
		return ""
	}
	title := p.open.title
	p.open = nil
	if m.by == "" {
		return ""
	}
	return "  answered by " + printable(m.by) + ": " + title
}

// key gives a keypress to the open ask. When it finishes the form, line is for
// the transcript and cmd sends the answer. Esc declines.
func (p *askPanel) key(msg tea.KeyMsg) (line string, cmd tea.Cmd) {
	a := p.open
	typed := a.input.Value()
	switch msg.String() {
	case "esc":
		typed = "/d"
	case "enter":
	default:
		a.input, cmd = a.input.Update(msg)
		return "", cmd
	}
	a.input.Reset()
	res, done, problem := a.form.Answer(typed)
	a.problem = problem
	if !done {
		return "", nil
	}
	p.open = nil
	respond := p.respond
	return "  " + outcome(res) + ": " + a.title, func() tea.Msg {
		if err := respond(a.id, res); err != nil {
			return askFailedMsg{err: err}
		}
		return nil
	}
}

// outcome is the user's answer in a word. A plain approval is a form with one
// boolean, so accepting it with "n" is a refusal.
func outcome(res core.ElicitationResult) string {
	ok, isConfirm := res.Content["confirm"].(bool)
	switch {
	case res.Action == "cancel":
		return "cancelled"
	case res.Action == "decline", isConfirm && !ok:
		return "declined"
	case isConfirm:
		return "approved"
	}
	return "answered"
}

// view is the question and the input line, for the bottom of the screen.
func (p *askPanel) view() string {
	a := p.open
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(accentColor).Render("? " + a.title))
	if a.problem != "" {
		fmt.Fprintf(&b, "\n  (%s)", a.problem)
	}
	b.WriteString("\n" + printable(a.form.Prompt()) + a.input.View())
	b.WriteString("\n" + lipgloss.NewStyle().Faint(true).Render("  enter answers · esc declines"))
	return b.String()
}

// printable shows control characters as escapes. A model or a server writes the
// text of an ask, and a raw escape sequence could move the cursor and hide what
// the user is about to approve.
func printable(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			fmt.Fprintf(&b, "\\u%04x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
