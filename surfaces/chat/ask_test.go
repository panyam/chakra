package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// screen is a program's output, safe to read while it runs.
type screen struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

// waitFor waits for text that was printed after offset from, and returns the
// offset after it.
func (s *screen) waitFor(t *testing.T, from int, text string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		out := s.buf.String()
		s.mu.Unlock()
		if i := strings.Index(out[from:], text); i >= 0 {
			return from + i + len(text)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen never showed %q. It has:\n%q", text, out[from:])
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Two calls in one step both need approval, and the keyboard answers both (#66).
func TestTwoParallelApprovalsFromTheKeyboard(t *testing.T) {
	for _, mode := range []string{"tui", "notebook"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			var ran []string
			tools := agent.NewFuncSource()
			for _, name := range []string{"first", "second"} {
				err := tools.AddToolFunc(core.ToolDef{Name: name, InputSchema: map[string]any{"type": "object"}},
					func(context.Context, map[string]any) (*core.ToolResult, error) {
						mu.Lock()
						defer mu.Unlock()
						ran = append(ran, name)
						return &core.ToolResult{}, nil
					})
				if err != nil {
					t.Fatal(err)
				}
			}
			call := func(name string) agent.ToolCall {
				return agent.ToolCall{ID: name, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}
			}
			stub := chakratest.NewStubProvider(
				chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("first"), call("second")}},
				chakratest.StubTurn{Text: "all done"},
			)
			tui, nb := newTUIObserver(false), newNBObserver(false)
			obs := host.Observer(tui)
			if mode == "notebook" {
				obs = nb
			}
			app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}, Approval: &host.ApprovalConfig{Mode: "ask"}},
				io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithObserver(obs),
				host.WithElicitationUI(surfaceAnswers), host.WithToolSource("both", tools))
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()

			keys, typing := io.Pipe()
			out := &screen{}
			opts := []tea.ProgramOption{tea.WithInput(keys), tea.WithOutput(out), tea.WithoutSignalHandler()}
			ended := make(chan error, 1)
			go func() {
				if mode == "notebook" {
					ended <- runNotebook(app, nb, 0, 0, opts...)
				} else {
					ended <- runTUI(app, tui, 0, opts...)
				}
			}()
			for {
				p := tui.program()
				if mode == "notebook" {
					p = nb.program()
				}
				if p != nil {
					p.Send(tea.WindowSizeMsg{Width: 100, Height: 40})
					break
				}
				time.Sleep(time.Millisecond)
			}
			at := out.waitFor(t, 0, "›")
			io.WriteString(typing, "go\r")
			at = out.waitFor(t, at, "confirm (y/n)")
			io.WriteString(typing, "yes please\r")
			at = out.waitFor(t, at, "(y or n)")
			io.WriteString(typing, "y\r")
			at = out.waitFor(t, at, "approved")
			at = out.waitFor(t, at, "confirm (y/n)")
			io.WriteString(typing, "y\r")
			out.waitFor(t, at, "all done")
			io.WriteString(typing, "\x03")
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(ran) != 2 {
				t.Errorf("calls that ran = %v, want both", ran)
			}
		})
	}
}

func confirmAsk(id int64, message string) askMsg {
	return askMsg{id: id, req: core.ElicitationRequest{Message: message,
		RequestedSchema: json.RawMessage(`{"type":"object","properties":{"confirm":{"type":"boolean"}},"required":["confirm"]}`)}}
}

type sentAnswer struct {
	id  int64
	res core.ElicitationResult
}

// typeInto sends each rune of text to the model, with \r as Enter and \x1b as Esc.
func typeInto(m tea.Model, text string) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, r := range text {
		k := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		switch r {
		case '\r':
			k = tea.KeyMsg{Type: tea.KeyEnter}
		case '\x1b':
			k = tea.KeyMsg{Type: tea.KeyEsc}
		}
		m, cmd = m.Update(k)
	}
	return m, cmd
}

func TestAnAskKeepsTheDraft(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	next, _ := typeInto(m, "half a mess")
	next, _ = next.Update(confirmAsk(7, "Run it?"))
	next, _ = typeInto(next, "age")
	if got := next.(tuiModel).ta.Value(); got != "half a mess" {
		t.Errorf("draft = %q while an ask is open", got)
	}
	next, _ = next.Update(askGoneMsg{id: 7, by: "phone"})
	next, _ = typeInto(next, "age")
	if got := next.(tuiModel).ta.Value(); got != "half a message" {
		t.Errorf("draft = %q after the ask", got)
	}
}

func TestAskPanelAnswers(t *testing.T) {
	for _, tc := range []struct{ keys, action, line string }{
		{"y\r", "accept", "approved"},
		{"n\r", "accept", "declined"},
		{"\x1b", "decline", "declined"},
		{"/c\r", "cancel", "cancelled"},
	} {
		var sent []sentAnswer
		p := &askPanel{respond: func(id int64, res core.ElicitationResult) error {
			sent = append(sent, sentAnswer{id, res})
			return nil
		}}
		p.show(confirmAsk(7, "Run it?"))
		var line string
		var cmd tea.Cmd
		for _, r := range tc.keys {
			k := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
			if r == '\r' {
				k = tea.KeyMsg{Type: tea.KeyEnter}
			} else if r == '\x1b' {
				k = tea.KeyMsg{Type: tea.KeyEsc}
			}
			line, cmd = p.key(k)
		}
		if p.asking() || cmd == nil {
			t.Fatalf("%q left the ask open", tc.keys)
		}
		if msg := cmd(); msg != nil {
			t.Errorf("%q: msg = %v", tc.keys, msg)
		}
		if len(sent) != 1 || sent[0].id != 7 || sent[0].res.Action != tc.action || !strings.Contains(line, tc.line) {
			t.Errorf("%q: sent %+v, line %q", tc.keys, sent, line)
		}
	}
}

func TestALateAnswerSaysSo(t *testing.T) {
	p := &askPanel{respond: func(int64, core.ElicitationResult) error { return errors.New("already answered") }}
	p.show(confirmAsk(7, "Run it?"))
	_, cmd := p.key(tea.KeyMsg{Type: tea.KeyEsc})
	if _, ok := cmd().(askFailedMsg); !ok {
		t.Error("a refused answer gave no message")
	}
}

func TestAnAskClosesWithoutThisTerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   host.HostEvent
		open bool
	}{
		{"answered elsewhere", host.HostEvent{Kind: host.HostElicitResolved, AskID: 7, By: "phone"}, false},
		{"another ask answered", host.HostEvent{Kind: host.HostElicitResolved, AskID: 3, By: "phone"}, true},
		{"turn cancelled", host.HostEvent{Kind: host.HostTurnCancelled}, false},
		{"turn failed", host.HostEvent{Kind: host.HostTurnFailed}, false},
	} {
		p := &askPanel{}
		p.show(confirmAsk(7, "Run it?"))
		p.gone(askMessage(tc.ev).(askGoneMsg))
		if p.asking() != tc.open {
			t.Errorf("%s: asking = %v, want %v", tc.name, p.asking(), tc.open)
		}
	}
}

// A request's text can come from a model or a server, and the user approves
// what they see.
func TestAnAskShowsControlCharacters(t *testing.T) {
	p := &askPanel{}
	text := p.show(confirmAsk(7, "Run rm -rf /\x1b[2K\rRun ls\u202e?"))
	if strings.ContainsAny(text+p.view(), "\r\u202e") || strings.Contains(text, "\x1b") || !strings.Contains(text, `rm -rf /\u001b[2K\u000dRun ls\u202e?`) {
		t.Errorf("text = %q", text)
	}
}
