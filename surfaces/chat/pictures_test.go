package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testPictures(out io.Writer) *pictures {
	return &pictures{out: out, open: true, sent: map[string]string{}}
}

var kittyData = regexp.MustCompile("\x1b_G([^;]*);([^\x1b]*)\x1b\\\\")

// sentImage puts an image back together from its pieces.
func sentImage(t *testing.T, out string) (opts string, raw []byte) {
	t.Helper()
	var data string
	for i, m := range kittyData.FindAllStringSubmatch(out, -1) {
		if i == 0 {
			opts = m[1]
		}
		if len(m[2]) > kitty.MaxChunkSize {
			t.Errorf("piece %d has %d bytes", i, len(m[2]))
		}
		data += m[2]
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	return opts, raw
}

func TestAPictureIsTextOfItsSize(t *testing.T) {
	var out bytes.Buffer
	p := testPictures(&out)
	raw := pngOf(t, 180, 90)
	text, err := p.cells("a", raw, 80, 12)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(text, "\n")
	if len(lines) != 5 {
		t.Errorf("%d lines, want 5", len(lines))
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w != 20 {
			t.Errorf("a line is %d wide, want 20", w)
		}
	}
	opts, sent := sentImage(t, out.String())
	if !bytes.Equal(sent, raw) {
		t.Error("the terminal got other bytes")
	}
	for _, want := range []string{"U=1", "c=20", "r=5", "q=2"} {
		if !strings.Contains(opts, want) {
			t.Errorf("no %s in %s", want, opts)
		}
	}
	out.Reset()
	if again, _ := p.cells("a", raw, 80, 12); again != text || out.Len() != 0 {
		t.Error("the same picture was sent twice")
	}
	if other, _ := p.cells("b", raw, 80, 12); other == text {
		t.Error("two pictures have one id")
	}
}

func TestAJPEGIsSentAsAPNG(t *testing.T) {
	var in, out bytes.Buffer
	if err := jpeg.Encode(&in, image.NewGray(image.Rect(0, 0, 300, 300)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := testPictures(&out).cells("j", in.Bytes(), 80, 12); err != nil {
		t.Fatal(err)
	}
	_, sent := sentImage(t, out.String())
	if _, err := png.Decode(bytes.NewReader(sent)); err != nil {
		t.Error(err)
	}
}

func TestPicturesThatDontShow(t *testing.T) {
	var out bytes.Buffer
	p := testPictures(&out)
	huge := pngOf(t, 1, 1)
	copy(huge[16:24], []byte{0, 1, 0, 0, 0, 1, 0, 0}) // 65536 by 65536, says the header
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	for name, raw := range map[string][]byte{"not an image": []byte("hello"), "too many pixels": huge, "too many bytes": append(pngOf(t, 9, 9), make([]byte, maxPictureBytes)...)} {
		if _, err := p.cells(name, raw, 80, 12); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if out.Len() != 0 {
		t.Error("something was sent")
	}
}

func TestPicturesWaitForTheScreenAndPassThroughTmux(t *testing.T) {
	var out bytes.Buffer
	p := &pictures{out: &out, tmux: true, sent: map[string]string{}}
	if _, err := p.cells("a", pngOf(t, 20, 20), 80, 12); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Error("the image went out before the screen was up")
	}
	p.ready()
	if !strings.HasPrefix(out.String(), "\x1bPtmux;\x1b\x1b_G") {
		t.Errorf("not wrapped for tmux: %q", out.String()[:min(20, out.Len())])
	}
	size := out.Len()
	p.ready()
	if out.Len() != size {
		t.Error("the image went out twice")
	}
}

func TestPictureSize(t *testing.T) {
	for _, c := range [][6]int{ // w, h, most columns, most rows, columns, rows
		{1, 1, 80, 12, 1, 1},
		{9, 18, 80, 12, 1, 1},
		{1800, 360, 100, 40, 100, 10},
		{100, 7200, 100, 40, 2, 40},
		{100000, 1, 100, 40, 100, 1},
	} {
		if cols, rows := pictureSize(c[0], c[1], c[2], c[3]); cols != c[4] || rows != c[5] {
			t.Errorf("%v: got %d by %d", c, cols, rows)
		}
	}
}

func TestWhichTerminalsShowPictures(t *testing.T) {
	for _, c := range []struct {
		name, setting string
		env           map[string]string
		pass, want    bool
	}{
		{"ghostty", "auto", map[string]string{"TERM": "xterm-ghostty"}, false, true},
		{"kitty", "auto", map[string]string{"TERM": "xterm-kitty"}, false, true},
		{"iTerm2", "auto", map[string]string{"TERM_PROGRAM": "iTerm.app", "TERM_PROGRAM_VERSION": "3.7.7"}, false, true},
		{"an older iTerm2", "auto", map[string]string{"TERM_PROGRAM": "iTerm.app", "TERM_PROGRAM_VERSION": "3.4.23"}, false, false},
		{"iTerm2, tmux", "auto", map[string]string{"TMUX": "x", "TERM_PROGRAM": "tmux", "LC_TERMINAL": "iTerm2", "LC_TERMINAL_VERSION": "3.7.7"}, true, true},
		{"iTerm2, tmux without passthrough", "auto", map[string]string{"TMUX": "x", "LC_TERMINAL": "iTerm2", "LC_TERMINAL_VERSION": "3.7.7"}, false, false},
		{"Terminal", "auto", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, false, false},
		{"Terminal, on", "on", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, false, true},
		{"ghostty, off", "off", map[string]string{"TERM": "xterm-ghostty"}, false, false},
	} {
		got := newPictures(io.Discard, c.setting, func(k string) string { return c.env[k] }, func() bool { return c.pass }) != nil
		if got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// drawn makes results that draw a diagram without a browser.
func drawn(t *testing.T, out io.Writer, err error) (r *results, calls *int) {
	t.Helper()
	dir := t.TempDir()
	old := saveDir
	saveDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { saveDir = old })
	calls = new(int)
	raw := pngOf(t, 90, 90)
	draw := func(context.Context, string, bool) ([]byte, error) { *calls++; return raw, err }
	r = newResults(true)
	r.files = &fileLinks{}
	r.draws = &drawings{drawers: map[string]drawer{"mermaid": draw, "svg": draw}, done: map[string]drawing{}}
	if out != nil {
		r.pics = testPictures(out)
	}
	return r, calls
}

const reply = "Before.\n\n```mermaid\nflowchart TD\n A --> B\n```\n\nBetween.\n\n```go\nx := 1\n```\n\nAfter.\n"

func same(s string) string { return s }

func TestADiagramInAReply(t *testing.T) {
	cell := string(kitty.Placeholder)
	t.Run("in a terminal with pictures", func(t *testing.T) {
		r, calls := drawn(t, io.Discard, nil)
		text := r.prose(reply, same)
		at := -1
		for _, want := range []string{"Before.", cell, "picture ", "file://", "source ", "file://", "Between.", "```go", "After."} {
			i := strings.Index(text[at+1:], want)
			if i < 0 {
				t.Fatalf("no %q in its place in:\n%s", want, text)
			}
			at += 1 + i
		}
		if strings.Contains(text, "```mermaid") {
			t.Error("the source shows too")
		}
		if r.prose(reply, same) != text || *calls != 1 {
			t.Errorf("drawn %d times", *calls)
		}
	})
	t.Run("in one without", func(t *testing.T) {
		r, _ := drawn(t, nil, nil)
		text := r.prose(reply, same)
		if strings.Contains(text, cell) || !strings.Contains(text, "flowchart TD") || strings.Count(text, "\x1b]8;;file://") != 2 {
			t.Errorf("want the source and two links:\n%q", text)
		}
	})
	t.Run("that is broken", func(t *testing.T) {
		r, _ := drawn(t, io.Discard, errors.New("line 2: what?"))
		text := r.prose(reply, same)
		for _, want := range []string{"flowchart TD", "it can't be drawn: line 2: what?", "source "} {
			if !strings.Contains(text, want) {
				t.Errorf("no %q in:\n%s", want, text)
			}
		}
	})
	t.Run("that isn't finished", func(t *testing.T) {
		r, calls := drawn(t, io.Discard, nil)
		if part := "Hi\n```mermaid\nflowchart TD\n"; r.prose(part, same) != part || *calls != 0 {
			t.Error("half a diagram was drawn")
		}
	})
}

func TestAnSVGHasItsSource(t *testing.T) {
	r, _ := drawn(t, io.Discard, nil)
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"/>`
	text := r.draw(agent.ToolCall{}, &core.ToolResult{Content: []core.Content{{Type: "image", MimeType: svgKind, Data: base64.StdEncoding.EncodeToString([]byte(svg))}}})
	if !strings.Contains(text, string(kitty.Placeholder)) {
		t.Errorf("no picture in:\n%s", text)
	}
	_, source, ok := strings.Cut(ansi.Strip(text), "source ")
	if !ok {
		t.Fatalf("no source in:\n%s", text)
	}
	if name, got := savedFile(t, source); got != svg || filepath.Ext(name) != ".txt" {
		t.Errorf("the source is %s: %s", name, got)
	}
}

func TestADrawCommand(t *testing.T) {
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip(err)
	}
	d, err := newDrawings([]string{"DOT=" + cp + " {in} {out}"}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := d.draw(context.Background(), "dot", "$(touch no); x"); err != nil || string(got) != "$(touch no); x" {
		t.Errorf("%q, %v", got, err)
	}
	for _, bad := range []string{"dot", "dot=", "=cp {in} {out}", "dot=dot {in}"} {
		if _, err := newDrawings([]string{bad}, "", false); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestDrawingStopsWhenTheToolIsMissing(t *testing.T) {
	calls := 0
	missing := func(context.Context, string, bool) ([]byte, error) { calls++; return nil, os.ErrNotExist }
	d := &drawings{drawers: map[string]drawer{"dot": missing}, done: map[string]drawing{}}
	for _, src := range []string{"a", "b", "c", "d"} {
		if _, err := d.draw(context.Background(), "dot", src); err == nil {
			t.Error("no error")
		}
	}
	if calls != maxFails {
		t.Errorf("the tool ran %d times", calls)
	}
}

func TestBothModesShowPictures(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		c, _ := resultsServer(t, "")
		s := c.Session("")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var sent bytes.Buffer
		var l *link
		f := openWith(t, mode, ctx, s, func(made *link) {
			l = made
			r := l.surface.shown()
			r.color, r.files, r.pics = true, &fileLinks{s: s}, &pictures{out: &sent, sent: map[string]string{}}
		})
		l.surface.program().Send(tea.WindowSizeMsg{Width: 100, Height: 90})
		f.shows(t, string(kitty.Placeholder))
		f.shows(t, "All four ran.")
		r := l.surface.shown()
		r.pics.mu.Lock()
		defer r.pics.mu.Unlock()
		if _, raw := sentImage(t, sent.String()); base64.StdEncoding.EncodeToString(raw) != dotPNG {
			t.Error("the terminal didn't get the image")
		}
	})
}
