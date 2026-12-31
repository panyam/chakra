package main

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/server/hostclient"
)

// fullTerm is a terminal in one of the bubbletea modes.
type fullTerm struct {
	*screen
	keys  *io.PipeWriter
	ended chan error
	at    int
}

// open starts mode on a session. It returns once the input shows.
func open(t *testing.T, mode string, s *hostclient.Session) *fullTerm {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return openWith(t, mode, ctx, s, func(*link) {})
}

// openWith is open with a change to the link before the mode starts.
func openWith(t *testing.T, mode string, ctx context.Context, s *hostclient.Session, change func(*link)) *fullTerm {
	t.Helper()
	in, keys := io.Pipe()
	f := &fullTerm{screen: &screen{}, keys: keys, ended: make(chan error, 1)}
	opts := []tea.ProgramOption{tea.WithInput(in), tea.WithOutput(f), tea.WithoutSignalHandler()}
	var surface linkSurface
	if mode == "notebook" {
		nb := newNBObserver(false)
		surface = nb
		l := newLink(ctx, s, nb)
		change(l)
		go func() { f.ended <- runNotebook(l, nb, 0, 0, opts...) }()
	} else {
		tui := newTUIObserver(false)
		surface = tui
		l := newLink(ctx, s, tui)
		change(l)
		go func() { f.ended <- runTUI(l, tui, 0, opts...) }()
	}
	for surface.program() == nil {
		time.Sleep(time.Millisecond)
	}
	surface.program().Send(tea.WindowSizeMsg{Width: 100, Height: 40})
	return f
}

func (f *fullTerm) shows(t *testing.T, text string) {
	t.Helper()
	f.at = f.waitFor(t, f.at, text)
}

func bothModes(t *testing.T, test func(t *testing.T, mode string)) {
	for _, mode := range []string{"tui", "notebook"} {
		t.Run(mode, func(t *testing.T) { test(t, mode) })
	}
}

// Another client starts the turn and answers its approval. This terminal shows
// the message, the prompt until it is answered, and the answer.
func TestATurnFromAnotherClient(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		d := serve(t, "ask", toolCall("deploy"), chakratest.StubTurn{Text: "all done"})
		f := open(t, mode, d.client.Session(""))
		f.shows(t, "message, or /command")
		phone := d.terminal(t)
		phone.shows(t, "> ")
		io.WriteString(phone.keys, "ship it\n")
		f.shows(t, "ship it")
		f.shows(t, "confirm (y/n)")
		phone.shows(t, "confirm (y/n)")
		io.WriteString(phone.keys, "y\n")
		f.shows(t, "approved on terminal")
		<-d.started
		close(d.release)
		f.shows(t, "all done")
		io.WriteString(f.keys, "\x03")
		if err := <-f.ended; err != nil {
			t.Fatal(err)
		}
	})
}

// A terminal that joins later shows the whole conversation, once and in order.
func TestTheConversationSoFar(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		var turns []chakratest.StubTurn
		for i := range 8 {
			turns = append(turns, chakratest.StubTurn{Text: fmt.Sprintf("answer-%d", i)})
		}
		d := serve(t, "allow", turns...)
		for i := range turns {
			if _, err := d.client.Session("").Submit(context.Background(), fmt.Sprintf("question-%d", i), hostclient.SubmitOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		f := open(t, mode, d.client.Session(""))
		f.waitFor(t, 0, "answer-7")
		if mode == "notebook" {
			return // it redraws the whole screen, so counting shows nothing
		}
		for i := range turns {
			f.shows(t, fmt.Sprintf("question-%d", i))
			f.shows(t, fmt.Sprintf("answer-%d", i))
		}
	})
}

func TestAServerThatRefusesTheSession(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		f := open(t, mode, serve(t, "allow").client.Session("nope"))
		select {
		case err := <-f.ended:
			if err == nil || !strings.Contains(err.Error(), "nope") {
				t.Errorf("err = %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the program didn't end")
		}
	})
}

func TestPrinterKeepsTheOrder(t *testing.T) {
	p := &printer{}
	if p.print("one") == nil {
		t.Fatal("the first line didn't print")
	}
	if p.print("two") != nil || p.print("three") != nil {
		t.Fatal("a line printed beside another")
	}
	if strings.Join(p.queue, ",") != "two,three" || p.next() == nil || p.next() != nil {
		t.Fatalf("queue = %v", p.queue)
	}
	if p.print("four") == nil {
		t.Fatal("printing stopped after the queue was empty")
	}
}

func TestTurnState(t *testing.T) {
	var s turnState
	s.began("a")
	s.done("late")
	if !s.running {
		t.Error("the end of another turn ended this one")
	}
	s.done("")
	if !s.running {
		t.Error("the end of a command ended the turn")
	}
	s.done("a")
	if s.running || s.refused(turnRefusedMsg{id: "a", err: context.Canceled}) != "" {
		t.Error("a turn that ended was refused too")
	}
	s.began("b")
	if s.refused(turnRefusedMsg{id: "b", err: context.Canceled}) == "" || s.running {
		t.Error("a refused message left the turn running")
	}
}

// The interactive modes reach the session through the client only, so they work
// the same with a server elsewhere (#704). main.go and exec.go build the App.
func TestInteractiveModesDontUseTheApp(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "main.go" || name == "exec.go" {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "serveInProcess" {
				continue // it hands the App to the server
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "App" {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "host" {
						t.Errorf("%s uses host.App", fset.Position(sel.Pos()))
					}
				}
				return true
			})
		}
	}
	if checked < 5 {
		t.Errorf("checked %d files", checked)
	}
}

const (
	ctrlX = "\x18"
	esc   = "\x1b"
)

// The key stops a turn that another client started, and the other client sees
// it end.
func TestStopKeyEndsTheTurnForEveryClient(t *testing.T) {
	for _, tc := range []struct{ mode, key, setting string }{
		{"tui", esc, ""},
		{"tui", ctrlX, ""},
		{"notebook", ctrlX, ""},
		{"notebook", "\x07", "ctrl+g"},
	} {
		t.Run(tc.mode+" "+tc.setting+strconv.QuoteToASCII(tc.key), func(t *testing.T) {
			d := serve(t, "allow", toolCall("deploy"), chakratest.StubTurn{Text: "never said"})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := openWith(t, tc.mode, ctx, d.client.Session(""), func(l *link) { l.stopKey = tc.setting })
			other := d.terminal(t)
			other.shows(t, "> ")
			io.WriteString(other.keys, "ship it\n")
			<-d.started
			f.shows(t, "stop the turn")
			io.WriteString(f.keys, tc.key)
			other.shows(t, "cancelled")
			f.shows(t, "cancelled")
			f.shows(t, "history") // the help of an idle prompt
		})
	}
}

// Esc declines the request that is open, and the turn goes on. The stop key ends
// the turn and takes the request away.
func TestStopKeyWithAnOpenRequest(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		for _, tc := range []struct{ key, want string }{{esc, "went on"}, {ctrlX, "cancelled"}} {
			d := serve(t, "ask", toolCall("deploy"), chakratest.StubTurn{Text: "went on"})
			f := open(t, mode, d.client.Session(""))
			f.shows(t, "message, or /command")
			io.WriteString(f.keys, "ship it\r")
			f.shows(t, "confirm (y/n)")
			io.WriteString(f.keys, tc.key)
			f.shows(t, tc.want)
			f.shows(t, "history")
		}
	})
}
