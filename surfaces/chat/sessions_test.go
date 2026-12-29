package main

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/hostclient"
)

// roster is a server with a session per title. Each session's model repeats
// one answer, "from <title>".
func roster(t *testing.T, titles ...string) (*hostclient.Client, map[string]string) {
	t.Helper()
	made := 0
	mgr := server.NewSessionManager(func(context.Context) (*host.App, error) {
		text := "from a new session"
		if made < len(titles) {
			text = "from " + titles[made]
		}
		made++
		turns := make([]chakratest.StubTurn, 5)
		for i := range turns {
			turns[i].Text = text
		}
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}}, io.Discard, strings.NewReader(""),
			host.WithProvider(chakratest.NewStubProvider(turns...)), host.WithElicitationUI(surfaceAnswers))
	})
	t.Cleanup(mgr.CloseAll)
	ts := httptest.NewServer(server.HandlerWithSessions(mgr))
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	c := hostclient.New(ts.URL, hostclient.Options{})
	ids := map[string]string{}
	for _, title := range titles {
		s, err := c.CreateSession(context.Background(), hostclient.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetTitle(context.Background(), title); err != nil {
			t.Fatal(err)
		}
		ids[title] = s.ID()
	}
	return c, ids
}

// B: a switch moves this terminal, and the other one stays where it was.
func TestPlainSwitchesOnlyThisTerminal(t *testing.T) {
	c, ids := roster(t, "alpha", "beta")
	other := terminalOn(t, c.Session(ids["alpha"]))
	other.shows(t, "> ")

	in, keys := io.Pipe()
	out := &screen{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines := readLines(ctx, in)
	next := make(chan *hostclient.Session, 1)
	run := func(id string) {
		s, err := plainLoop(ctx, c.Session(id), &switcher{c: c, current: id}, lines, out, false, nil)
		if err != nil && ctx.Err() == nil {
			t.Error(err)
		}
		next <- s
	}
	go run(ids["alpha"])
	at := out.waitFor(t, 0, "> ")
	io.WriteString(keys, "/sessions\n")
	at = out.waitFor(t, at, "alpha")
	at = out.waitFor(t, at, "this one")
	io.WriteString(keys, "/resume nope\n")
	at = out.waitFor(t, at, `no session "nope"`)
	at = out.waitFor(t, at, "> ")
	io.WriteString(keys, "/resume "+ids["beta"]+"\n")
	s := <-next
	if s == nil || s.ID() != ids["beta"] {
		t.Fatalf("next = %v", s)
	}
	go run(s.ID())
	at = out.waitFor(t, at, "> ")
	io.WriteString(keys, "hello\n")
	out.waitFor(t, at, "from beta")

	io.WriteString(other.keys, "still here\n")
	other.shows(t, "from alpha")
}

func terminalOn(t *testing.T, s *hostclient.Session) *plainTerm {
	in, keys := io.Pipe()
	p := &plainTerm{screen: &screen{}, keys: keys, ended: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { p.ended <- runPlain(ctx, s, in, p, false, nil) }()
	return p
}

func TestSwitcher(t *testing.T) {
	c, ids := roster(t, "alpha", "beta")
	w := &switcher{c: c, current: ids["alpha"]}
	ctx := context.Background()
	for _, tc := range []struct{ line, err, message string }{
		{"/sessions " + ids["alpha"], "", "already on"},
		{"/sessions delete " + ids["alpha"], "Switch to another", ""},
		{"/sessions delete", "usage", ""},
		{"/sessions rename " + ids["beta"], "usage", ""},
		{"/sessions rename " + ids["beta"] + " gamma ray", "", "renamed to gamma ray"},
		{"/sessions rename nope x", "nope", ""},
		{"/sessions two words", "usage", ""},
		{"/resume", "usage", ""},
	} {
		res, err := w.run(ctx, tc.line)
		if (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) || err == nil && !strings.Contains(res.message, tc.message) {
			t.Errorf("%s: %+v, %v", tc.line, res, err)
		}
	}
	if res, err := w.run(ctx, "/sessions find GAMMA"); err != nil || len(res.list) != 1 || res.list[0].GetSessionId() != ids["beta"] {
		t.Errorf("find: %+v, %v", res, err)
	}
	if res, err := w.run(ctx, "/sessions find zzz"); err != nil || res.list == nil || len(res.list) != 0 {
		t.Errorf("find nothing: %+v, %v", res, err)
	}
	if _, err := w.run(ctx, "/sessions delete "+ids["beta"]); err != nil {
		t.Error(err)
	}
	if res, _ := w.run(ctx, "/sessions"); len(res.list) != 1 {
		t.Errorf("after the delete: %v", res.list)
	}
	if res, err := w.run(ctx, "/sessions new"); err != nil || res.next == nil {
		t.Errorf("new: %+v, %v", res, err)
	}
	var none *switcher
	if none.owns("/sessions") || w.owns("/sessionsx") || w.owns("hello") {
		t.Error("owns the wrong lines")
	}
}

// In the TUI and the notebook the picker opens over the input, r prepares a
// rename, and Enter switches, also while a turn runs.
func TestPickerInBothModes(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		c, ids := roster(t, "alpha", "beta")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		sw := &switcher{c: c, current: ids["alpha"]}
		var l *link
		f := openWith(t, mode, ctx, c.Session(ids["alpha"]), func(made *link) { made.sessions = sw; l = made })
		f.shows(t, "session "+ids["alpha"])
		io.WriteString(f.keys, "/sessions\r")
		f.shows(t, "+ new session")
		f.shows(t, "alpha")
		io.WriteString(f.keys, "r")
		f.shows(t, "/sessions rename "+ids["alpha"])
		io.WriteString(f.keys, "first\r")
		f.shows(t, "renamed to first")
		io.WriteString(f.keys, "/resume "+ids["beta"]+"\r")
		select {
		case err := <-f.ended:
			if err != nil || l.next == nil || l.next.ID() != ids["beta"] {
				t.Errorf("next = %v, err = %v", l.next, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the mode didn't end")
		}
	})
}

// A: without --session the first row starts a session and the others open one.
func TestStartupPicker(t *testing.T) {
	c, ids := roster(t, "alpha")
	for _, tc := range []struct{ name, keys, want string }{
		{"existing", "j\r", ids["alpha"]},
		{"leave", "\x03", ""},
		{"new", "\r", "new"},
	} {
		in, keys := io.Pipe()
		out := &screen{}
		got := make(chan *hostclient.Session, 1)
		go func() {
			s, err := (&switcher{c: c}).chooseSession(context.Background(), tea.WithInput(in), tea.WithOutput(out), tea.WithoutSignalHandler())
			if err != nil {
				t.Error(err)
			}
			got <- s
		}()
		out.waitFor(t, 0, "alpha")
		io.WriteString(keys, tc.keys)
		s := <-got
		switch {
		case tc.want == "" && s != nil, tc.want != "" && s == nil:
			t.Errorf("%s: session = %v", tc.name, s)
		case tc.want == "new" && s.ID() == ids["alpha"], tc.want == ids["alpha"] && s.ID() != tc.want:
			t.Errorf("%s: session = %s", tc.name, s.ID())
		}
	}
}

func TestSessionTitleIsPrintable(t *testing.T) {
	got := sessionTitle(&webv1.Session{Title: "a\x1b[2J\nb"})
	if got != `a\u001b[2J b` {
		t.Errorf("title = %q", got)
	}
	if got := sessionTitle(&webv1.Session{Title: strings.Repeat("é", 60)}); len([]rune(got)) != 40 {
		t.Errorf("long title = %q", got)
	}
}
