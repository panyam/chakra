package main

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"rsc.io/qr"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/hostclient"
)

const (
	lanURL    = "http://192.168.1.5:8090/chat/sessions/default"
	publicURL = "https://devbox.example.com/chat/sessions/default"
)

func linksTo(urls ...string) *webv1.GetSessionLinksResponse {
	r := &webv1.GetSessionLinksResponse{}
	for _, u := range urls {
		reach := webv1.LinkReach_LINK_REACH_NETWORK
		if u == publicURL {
			reach = webv1.LinkReach_LINK_REACH_PUBLIC
		}
		r.Links = append(r.Links, &webv1.SessionLink{Url: u, Reach: reach})
	}
	return r
}

// readsAs reports whether lines, drawn by qrLines, are the code for text.
func readsAs(t *testing.T, lines []string, text string) bool {
	t.Helper()
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		t.Fatal(err)
	}
	for y := -qrMargin; y < code.Size+qrMargin; y++ {
		row := []rune(ansi.Strip(lines[(y+qrMargin)/2]))
		for x := -qrMargin; x < code.Size+qrMargin; x++ {
			half := "█▀"
			if (y+qrMargin)%2 == 1 {
				half = "█▄"
			}
			if light := strings.ContainsRune(half, row[x+qrMargin]); light == code.Black(x, y) {
				return false
			}
		}
	}
	return true
}

func TestQRLines(t *testing.T) {
	for _, color := range []bool{true, false} {
		lines := qrLines(lanURL, color)
		if !readsAs(t, lines, lanURL) || readsAs(t, lines, strings.Replace(lanURL, "5", "6", 1)) {
			t.Errorf("color %v: the drawing isn't the link's code", color)
		}
		if strings.Contains(lines[0], "\x1b[") != color {
			t.Errorf("color %v: %q", color, lines[0])
		}
	}
	if qrLines(strings.Repeat("x", 5000), false) != nil {
		t.Error("a text too long for a code should have none")
	}
}

func TestShareText(t *testing.T) {
	const blocks = "█"
	secret := linksTo(lanURL)
	secret.TokenRequired = true
	for _, c := range []struct {
		name       string
		links      *webv1.GetSessionLinksResponse
		cols, rows int
		has, not   []string
	}{
		{"one address", linksTo(lanURL), 100, 40, []string{lanURL, "your network", blocks, "controls this session"}, []string{"sign-in"}},
		{"a public one", linksTo(lanURL, publicURL), 100, 40, []string{lanURL, publicURL, "(public)", "from anywhere"}, nil},
		{"a token", secret, 100, 40, []string{lanURL, "asks for the server's access token"}, []string{"controls this session"}},
		{"too narrow", linksTo(lanURL), 20, 40, []string{lanURL, "The QR codes need a window of"}, []string{blocks}},
		{"too low", linksTo(lanURL), 100, 10, []string{lanURL, "The QR codes need a window of"}, []string{blocks}},
		{"nobody else can reach it", linksTo(), 100, 40, []string{"Only this machine", "--addr :8090", "--public-url"}, []string{blocks}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := shareText(c.links, c.cols, c.rows)
			for _, s := range c.has {
				if !strings.Contains(got, s) {
					t.Errorf("no %q in:\n%s", s, got)
				}
			}
			for _, s := range c.not {
				if strings.Contains(got, s) {
					t.Errorf("%q in:\n%s", s, got)
				}
			}
		})
	}
}

// Every address gets a code, on one line when they fit and below each other
// when they don't.
func TestShareTextDrawsEveryCode(t *testing.T) {
	width := len([]rune(qrLines(publicURL, false)[0]))
	for _, cols := range []int{2*width + 10, width} {
		var drawn []string
		for _, l := range strings.Split(shareText(linksTo(lanURL, publicURL), cols, 40), "\n") {
			if strings.ContainsAny(l, "█▀▄") {
				drawn = append(drawn, l)
			}
		}
		for i, u := range []string{lanURL, publicURL} {
			want := qrLines(u, false)
			at := i * len(want)
			if cols > 2*width {
				at = 0
			}
			for y, line := range want {
				if at+y >= len(drawn) || !strings.Contains(drawn[at+y], line) {
					t.Fatalf("%d columns: row %d of the code for %s is missing", cols, y, u)
				}
			}
		}
	}
}

// shared is a server with addresses, and the client of a terminal on it.
func shared(t *testing.T) *hostclient.Client {
	t.Helper()
	mgr := server.NewSessionManager(nil)
	app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}}, io.Discard, strings.NewReader(""),
		host.WithProvider(chakratest.NewStubProvider()), host.WithElicitationUI(surfaceAnswers))
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetDefault(app)
	t.Cleanup(mgr.CloseAll)
	ts := httptest.NewServer(server.HandlerWithSessions(mgr, server.WithLinks(server.Links{
		Addresses: func() []string { return []string{"http://192.168.1.5:8090", "https://devbox.example.com"} },
	})))
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	return hostclient.New(ts.URL, hostclient.Options{})
}

func TestShareInBothModes(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		c := shared(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s := c.Session(server.DefaultSessionID)
		f := openWith(t, mode, ctx, s, func(l *link) { l.sessions = &switcher{c: c, current: s.ID()} })
		f.shows(t, "message, or /command")
		io.WriteString(f.keys, "/share\r")
		f.shows(t, "controls this session")
		all := f.screen.text()
		for _, u := range []string{lanURL, publicURL} {
			if code := qrLines(u, false); !strings.Contains(all, u) && mode == "tui" || !strings.Contains(all, code[len(code)/2]) {
				t.Errorf("the screen has no link or no code for %s", u)
			}
		}
		io.WriteString(f.keys, "/session\r")
		f.shows(t, "session")
	})
}

func TestShareWithoutAServer(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		f := open(t, mode, shared(t).Session(""))
		f.shows(t, "message, or /command")
		io.WriteString(f.keys, "/share\r")
		f.shows(t, "runs inside this terminal")
	})
	p := terminalOn(t, shared(t).Session(""))
	p.shows(t, "> ")
	io.WriteString(p.keys, "/share\n")
	p.shows(t, "runs inside this terminal")
	p.shows(t, "> ")
}

func TestShareInPlainMode(t *testing.T) {
	c := shared(t)
	in, keys := io.Pipe()
	out := &screen{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go plainLoop(ctx, c.Session(server.DefaultSessionID), &switcher{c: c}, readLines(ctx, in), out, false, nil, newResults(false))
	at := out.waitFor(t, 0, "> ")
	io.WriteString(keys, "/share\n")
	at = out.waitFor(t, at, publicURL)
	at = out.waitFor(t, at, "from anywhere")
	out.waitFor(t, at, "> ")
}

func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
