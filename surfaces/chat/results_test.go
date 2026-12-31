package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

const dotPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

func textResult(s string) *core.ToolResult {
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
}

func rows(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "row %d\n", i)
	}
	return b.String()
}

// resultsServer runs a turn that calls each tool once, and serves its session.
// It counts the downloads of files.
func resultsServer(t *testing.T, token string) (c *hostclient.Client, downloads *int) {
	t.Helper()
	dir := t.TempDir()
	old := saveDir
	saveDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { saveDir = old })

	tools := agent.NewFuncSource()
	var turns []chakratest.StubTurn
	for _, r := range []struct {
		name string
		res  *core.ToolResult
	}{
		{"picture", &core.ToolResult{Content: []core.Content{{Type: "image", MimeType: "image/png", Data: dotPNG, Name: "dot"}}}},
		{"list", textResult(`[{"id":1,"title":"first"}]`)},
		{"check", &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: "argument not permitted"}}}},
		{"logs", textResult(rows(1000))},
	} {
		if err := tools.AddToolFunc(core.ToolDef{Name: r.name, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, map[string]any) (*core.ToolResult, error) { return r.res, nil }); err != nil {
			t.Fatal(err)
		}
		turns = append(turns, toolCall(r.name))
	}
	app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}, Offload: &host.OffloadConfig{}},
		io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider(append(turns, chakratest.StubTurn{Text: "All four ran."})...)),
		host.WithToolSource("ops", tools))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(context.Background(), "run them"); err != nil {
		t.Fatal(err)
	}
	downloads = new(int)
	h := server.Handler(app)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/blobs/") {
			*downloads++
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	return hostclient.New(ts.URL, hostclient.Options{By: clientLabel, Token: token}), downloads
}

// savedFile reads the file that a file:// link in text leads to.
func savedFile(t *testing.T, text string) (name, content string) {
	t.Helper()
	_, rest, ok := strings.Cut(text, "file://")
	if !ok {
		t.Fatalf("no saved file in:\n%s", text)
	}
	u, err := url.Parse("file://" + strings.Fields(rest)[0])
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.FromSlash(u.Path))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Base(u.Path), string(b)
}

func TestBothModesShowToolResults(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		c, _ := resultsServer(t, "")
		s := c.Session("")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var l *link
		f := openWith(t, mode, ctx, s, func(made *link) {
			l = made
			l.surface.shown().files = &fileLinks{s: s}
		})
		l.surface.program().Send(tea.WindowSizeMsg{Width: 100, Height: 90}) // room for all four
		for _, want := range []string{"✓ picture", "dot · image/png · 70 B", "file://", "✓ list", `"title": "first"`, "✗ check: argument not permitted", "✓ logs", "row 9", "/show 4 has the rest"} {
			f.shows(t, want)
		}
		f.shows(t, "All four ran.")
		io.WriteString(f.keys, "/show 4\r")
		f.shows(t, "── result 4 ──") // a long one shows from its start, also in the notebook
		f.shows(t, "row 9")
		if mode == "tui" {
			f.shows(t, "row 999")
		}
		io.WriteString(f.keys, "/show 9\r")
		f.shows(t, "there is no result 9. The last one is 4")
	})
}

func TestPlainShowsAToolResult(t *testing.T) {
	c, _ := resultsServer(t, "")
	in, keys := io.Pipe()
	out := &screen{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runPlain(ctx, c.Session(""), in, out, false, nil)
	at := out.waitFor(t, 0, "/show 4 has the rest")
	at = out.waitFor(t, at, "> ")
	io.WriteString(keys, "/show 4\n")
	at = out.waitFor(t, at, "row 999")
	out.waitFor(t, at, "> ") // the next line can be typed
}

// The three ways to a file: the server's address, a download when that address
// needs a token, and a saved file.
func TestLinksToAPicture(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString(dotPNG)
	for _, tc := range []struct {
		name           string
		remote, secret bool
		first, shown   string
		downloads      int
	}{
		{"a server", true, false, "/blobs/sha256:", "/blobs/sha256:", 0},
		{"a server with a token", true, true, "/show 1 gets it", "file://", 1},
		{"no server", false, false, "file://", "file://", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := ""
			if tc.secret {
				token = "s3cret"
			}
			c, downloads := resultsServer(t, token)
			s := c.Session("")
			calls, err := s.ToolCalls(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			r := newResults(false)
			r.files = &fileLinks{s: s, remote: tc.remote, secret: tc.secret}
			first := r.draw(calls[0].ToolCall, calls[0].Result)
			if !strings.Contains(first, tc.first) {
				t.Errorf("no %q in %q", tc.first, first)
			}
			whole, err := r.show(context.Background(), "/show 1")
			if err != nil || !strings.Contains(whole, tc.shown) {
				t.Errorf("/show: %q, %v", whole, err)
			}
			if strings.Contains(first+whole, "s3cret") {
				t.Error("a link has the token in it")
			}
			if *downloads != tc.downloads {
				t.Errorf("%d downloads, want %d", *downloads, tc.downloads)
			}
			if tc.shown == "file://" {
				name, content := savedFile(t, whole)
				if content != string(png) || filepath.Ext(name) != ".png" {
					t.Errorf("%s has %d bytes", name, len(content))
				}
			}
		})
	}
}

// A desktop opens a file by its ending, so one that can run scripts gets .txt.
func TestSavedFilesCantRun(t *testing.T) {
	dir := t.TempDir()
	old := saveDir
	saveDir = func() (string, error) { return dir, nil }
	defer func() { saveDir = old }()
	for kind, ext := range map[string]string{
		"image/png": ".png", "audio/mpeg": ".mp3", "image/svg+xml": ".txt", "text/html": ".txt", "application/json": ".txt",
		"application/pdf": ".bin", "application/x-sh": ".bin", "../../x": ".bin", "": ".bin",
	} {
		r := newResults(false)
		r.files = &fileLinks{}
		out := r.draw(agent.ToolCall{}, &core.ToolResult{Content: []core.Content{{Type: "image", MimeType: kind, Name: "../../evil.html", Data: "PHN2Zy8+"}}})
		if name, content := savedFile(t, out); filepath.Ext(name) != ext || content != "<svg/>" || strings.Contains(name, "evil") {
			t.Errorf("%q was saved as %s", kind, name)
		}
	}
	r := newResults(false)
	r.files = &fileLinks{}
	if out := r.draw(agent.ToolCall{}, &core.ToolResult{Content: []core.Content{{Type: "image", Data: "%%%"}}}); !strings.Contains(out, "can't be opened") {
		t.Errorf("broken data: %q", out)
	}
}

// A tool can't move the cursor, add a link or change the colors, in any field.
func TestAToolCantControlTheTerminal(t *testing.T) {
	bad := "a\x1b[2Jb\x1b]8;;http://evil.test\x07c\x1b]8;;\x07\rd\u009b1Ae\u202ef"
	r := newResults(false)
	out := r.draw(agent.ToolCall{}, &core.ToolResult{Content: []core.Content{
		{Type: "text", Text: bad},
		{Type: "text", MimeType: "text/x-go", Text: bad},
		{Type: "image", MimeType: bad, Name: bad, Data: "AA=="},
		{Type: "resource_link", URI: "https://x.test/" + bad, Name: bad, Description: bad},
		{Type: "resource", Resource: &core.ResourceContent{URI: bad, Text: bad}},
	}})
	if strings.ContainsAny(out, "\x1b\x07\r\u009b\u202e") || strings.Contains(out, "evil.test") {
		t.Errorf("control characters got through: %q", out)
	}
	if !strings.Contains(out, "ab") {
		t.Errorf("the text is gone: %q", out)
	}
}

func TestResultPreviews(t *testing.T) {
	long := strings.Repeat("x", 5000)
	res := func(mime, text string) *core.ToolResult {
		return &core.ToolResult{Content: []core.Content{{Type: "text", MimeType: mime, Text: text}}}
	}
	for _, c := range []struct {
		name  string
		res   *core.ToolResult
		lines int // of the preview, without the line about /show
		cut   bool
	}{
		{"nothing", &core.ToolResult{}, 0, false},
		{"no result", nil, 0, false},
		{"one line", res("", "ok"), 1, false},
		{"a little too long shows whole", res("", rows(12)), 12, false},
		{"long", res("", rows(13)), 10, true},
		{"one very long line", res("", long), 1, true},
		{"JSON", res("", `[1,2,3]`), 5, false},
		{"several items share the lines", &core.ToolResult{Content: []core.Content{{Type: "text", Text: rows(8)}, {Type: "text", Text: rows(30)}, {Type: "text", Text: "last"}}}, 10, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newResults(false)
			out := r.draw(agent.ToolCall{}, c.res)
			body, _, cut := strings.Cut(out, "\n… /show 1")
			lines := 0
			if body != "" {
				lines = strings.Count(body, "\n") + 1
			}
			if cut != c.cut || lines != c.lines || len(body) > 80*previewLines+10 {
				t.Errorf("%d lines, cut %v, want %d, %v:\n%s", lines, cut, c.lines, c.cut, out)
			}
		})
	}

	r := newResults(true)
	if out := r.link(part{uri: "https://x.test/"}); out != "\x1b]8;;https://x.test/\x07https://x.test/\x1b]8;;\x07" {
		t.Errorf("link = %q", out)
	}
	if out := r.draw(agent.ToolCall{}, res("text/x-diff", "-a\n+b")); !strings.Contains(out, "\x1b[") {
		t.Errorf("a diff has no color: %q", out)
	}
	if out := newResults(false).draw(agent.ToolCall{}, res("text/x-diff", "-a\n+b")); out != "-a\n+b" {
		t.Errorf("without color: %q", out)
	}
}

// Space goes from the preview to the whole result, then folds the cell, then
// shows the preview again. The other results of the cell stay.
func TestNotebookOpensAResultInPlace(t *testing.T) {
	obs := newNBObserver(false)
	m := newNotebookModel(&link{ctx: context.Background()}, obs, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 80, Height: 20})
	one, two := &agent.ToolCall{ID: "1", Name: "one"}, &agent.ToolCall{ID: "2", Name: "two"}
	for _, e := range []agent.Event{
		{Kind: agent.EventToolBegin, ToolCall: one}, {Kind: agent.EventToolBegin, ToolCall: two},
		{Kind: agent.EventToolEnd, ToolCall: one, ToolResult: textResult("short")},
		{Kind: agent.EventToolEnd, ToolCall: two, ToolResult: textResult(rows(300))},
	} {
		for _, msg := range obs.render(host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: e}) {
			m = send(m, msg)
		}
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyEsc})
	space := func() {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
		m = next.(notebookModel)
		if cmd != nil {
			m = send(m, cmd())
		}
	}
	shows := func(text string, want bool) {
		t.Helper()
		if got := strings.Contains(m.renderCells(), text); got != want {
			t.Fatalf("shows %q: %v, want %v:\n%s", text, got, want, m.renderCells())
		}
	}
	shows("/show 2", true)
	space()
	shows("row 299", true)
	shows("one: short", true)
	shows("/show 2", false)
	if m.vp.YOffset != 0 {
		t.Errorf("the opened cell starts %d lines above the screen", m.vp.YOffset)
	}
	space()
	shows("row 0", false)
	space()
	shows("/show 2", true)
	shows("row 299", false)
}

// The session's events can come again from the start. The numbers start again
// with them.
func TestNumbersStartAgainOnReset(t *testing.T) {
	r := newResults(false)
	for range 2 {
		if out := r.draw(agent.ToolCall{}, textResult(rows(50))); !strings.Contains(out, "/show 1 ") {
			t.Errorf("%q", out)
		}
		r.reset()
	}
	if _, err := r.show(context.Background(), "/show"); err == nil || !strings.Contains(err.Error(), "no tool has returned") {
		t.Errorf("err = %v", err)
	}
	if _, err := r.show(context.Background(), "/show x"); err == nil || !strings.Contains(err.Error(), "takes the number") {
		t.Errorf("err = %v", err)
	}
}
