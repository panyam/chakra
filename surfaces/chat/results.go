package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/alecthomas/chroma/v2/quick"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// previewLines is about how many lines of a result show at first.
const previewLines = 10

// results draws what the tools returned, and numbers each one for /show. The
// numbers count from the session's first event, so they are the same in every
// terminal that shows it.
type results struct {
	color bool
	md    *mdRenderer
	files *fileLinks // nil shows a file without a link

	mu    sync.Mutex
	width int
	kept  []keptResult
	cut   []int // the numbers of the shortened results since takeCut
}

type keptResult struct {
	res     *core.ToolResult
	preview string
}

func newResults(color bool) *results {
	return &results{color: color, md: newMDRenderer(color), width: 80}
}

// setWidth takes the terminal's width.
func (s *results) setWidth(w int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.width = max(20, w-host.ToolResultIndent)
	s.md.setWidth(s.width)
}

// reset forgets the results, because the session's events come again.
func (s *results) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept, s.cut = nil, nil
}

// takeCut returns the numbers of the shortened results since the last call.
func (s *results) takeCut() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.cut
	s.cut = nil
	return cut
}

// draw returns a preview of res (host.WithToolResults).
func (s *results) draw(_ agent.ToolCall, res *core.ToolResult) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.kept) + 1
	ref, start := offloaded(res)
	text, more := s.render(context.Background(), start, previewLines, false)
	if more || ref != "" {
		text += "\n" + s.dim(fmt.Sprintf("… /show %d has the rest", n))
		s.cut = append(s.cut, n)
	}
	text = strings.Trim(text, "\n")
	s.kept = append(s.kept, keptResult{res, text})
	return text
}

// whole returns result n with nothing left out. It downloads what the server
// keeps.
func (s *results) whole(ctx context.Context, n int) (string, error) {
	s.mu.Lock()
	if n < 1 || n > len(s.kept) {
		count := len(s.kept)
		s.mu.Unlock()
		if count == 0 {
			return "", errors.New("no tool has returned anything yet")
		}
		return "", fmt.Errorf("there is no result %d. The last one is %d", n, count)
	}
	res := s.kept[n-1].res
	s.mu.Unlock()
	if ref, _ := offloaded(res); ref != "" && s.files != nil {
		full, err := s.files.s.ToolResult(ctx, ref)
		if err != nil {
			return "", err
		}
		res = &full
	}
	text, _ := s.render(ctx, res, math.MaxInt, true)
	if text == "" {
		text = s.dim("(the tool returned nothing)")
	}
	return text, nil
}

// expand puts whole results in the place of the previews in body, which is
// text that the terminal renderer wrote.
func (s *results) expand(ctx context.Context, body string, numbers []int) (string, error) {
	for _, n := range numbers {
		text, err := s.whole(ctx, n)
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		preview := ""
		if n <= len(s.kept) {
			preview = s.kept[n-1].preview
		}
		s.mu.Unlock()
		body = strings.Replace(body, indentResult(preview), indentResult(text), 1)
	}
	return body, nil
}

func indentResult(text string) string {
	return strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", host.ToolResultIndent))
}

// show runs /show: "/show 3", or "/show" for the last result.
func (s *results) show(ctx context.Context, line string) (string, error) {
	_, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
	s.mu.Lock()
	n := max(1, len(s.kept))
	s.mu.Unlock()
	if arg = strings.TrimSpace(arg); arg != "" {
		var err error
		if n, err = strconv.Atoi(arg); err != nil {
			return "", errors.New("/show takes the number of a result, such as /show 3")
		}
	}
	text, err := s.whole(ctx, n)
	if err != nil {
		return "", err
	}
	return s.dim(fmt.Sprintf("── result %d ──", n)) + "\n" + text, nil
}

func isShow(line string) bool {
	name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	return name == "/show"
}

// render draws a result in about limit lines. more is true when it left some
// out. download lets it get files from a server (fileLinks.address).
func (s *results) render(ctx context.Context, res *core.ToolResult, limit int, download bool) (text string, more bool) {
	var out []string
	for _, p := range resultParts(res) {
		if limit <= 0 {
			more = true
			break
		}
		var drawn string
		var cut bool
		switch {
		case p.kind == linkKind:
			drawn = s.link(p)
		case p.isFile() || p.text == "":
			drawn = s.file(ctx, p, download)
		default:
			drawn, cut = s.text(p, limit)
			if p.uri != "" {
				drawn = s.dim(clean(p.uri)) + "\n" + drawn
			}
		}
		out = append(out, drawn)
		more = more || cut
		limit -= strings.Count(drawn, "\n") + 1
	}
	return strings.Join(out, "\n"), more
}

func (s *results) text(p part, limit int) (string, bool) {
	text, lang := strings.TrimRight(clean(p.text), "\n"), p.language()
	if lang == "json" && len(text) <= tooLong {
		var b bytes.Buffer
		if json.Indent(&b, []byte(text), "", "  ") == nil {
			text = b.String()
		}
	}
	text, more := s.start(text, limit)
	switch {
	case !s.color || lang == "" || len(text) > tooLong:
		return text, more
	case lang == "markdown":
		return s.md.render(text), more
	}
	style := "github"
	if lipgloss.HasDarkBackground() {
		style = "github-dark"
	}
	var b strings.Builder
	if quick.Highlight(&b, text, lang, "terminal256", style) != nil {
		return text, more
	}
	return strings.TrimRight(b.String(), "\n"), more
}

// start returns the first lines of text. A long line counts as the lines that
// it wraps to. A text that is only a little too long shows whole.
func (s *results) start(text string, limit int) (string, bool) {
	if limit > math.MaxInt/2 {
		return text, false
	}
	lines := strings.Split(text, "\n")
	rows := func(line string) int { return max(1, (ansi.StringWidth(line)+s.width-1)/s.width) }
	total := 0
	for _, l := range lines {
		if total += rows(l); total > limit+limit/4 {
			break
		}
	}
	if total <= limit+limit/4 {
		return text, false
	}
	var out []string
	for _, l := range lines {
		if h := rows(l); h > limit {
			if limit > 0 {
				out = append(out, ansi.Truncate(l, limit*s.width, "…"))
			}
			break
		} else {
			limit -= h
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n"), true
}

// file says what a file is, and where to open it.
func (s *results) file(ctx context.Context, p part, download bool) string {
	about := s.dim(describe(p))
	if s.files == nil || !p.isFile() {
		return about
	}
	addr, err := s.files.address(ctx, p, download)
	switch {
	case errors.Is(err, errOnShow):
		return about + s.dim(fmt.Sprintf(" · /show %d gets it", len(s.kept)+1))
	case err != nil:
		return about + s.dim(": it can't be opened: "+clean(err.Error()))
	}
	return about + "\n" + s.hyperlink(addr)
}

func (s *results) link(p part) string {
	label, uri := clean(p.name), clean(p.uri)
	scheme, _, _ := strings.Cut(strings.ToLower(uri), ":")
	switch {
	case scheme == "http" || scheme == "https" || scheme == "mailto":
		uri = s.hyperlink(uri)
	case label != "" && uri != "":
		uri = "(" + uri + ")"
	}
	out := strings.TrimSpace(label + " " + uri)
	if p.text != "" {
		out += "\n" + s.dim(strings.ReplaceAll(clean(p.text), "\n", " "))
	}
	return out
}

// describe names a file that has no text to show.
func describe(p part) string {
	name, kind := clean(p.name), clean(p.kind)
	if name == "" {
		name = clean(p.uri)
	}
	if kind == "" {
		kind = "unknown type"
	}
	size := fmt.Sprintf("%d B", p.size)
	switch {
	case p.size >= 1<<20:
		size = fmt.Sprintf("%.1f MB", float64(p.size)/(1<<20))
	case p.size >= 1<<10:
		size = fmt.Sprintf("%.0f KB", float64(p.size)/(1<<10))
	}
	if name != "" {
		kind = name + " · " + kind
	}
	return kind + " · " + size
}

// hyperlink shows addr, and makes it a link in a terminal that has them.
func (s *results) hyperlink(addr string) string {
	if !s.color {
		return addr
	}
	return ansi.SetHyperlink(addr) + addr + ansi.ResetHyperlink()
}

func (s *results) dim(text string) string {
	if !s.color || text == "" {
		return text
	}
	return "\x1b[2m" + text + "\x1b[0m"
}

// clean removes escape sequences and other control characters from a tool's
// text. One could move the cursor, or add a link.
func clean(text string) string {
	text = strings.ReplaceAll(ansi.Strip(strings.ReplaceAll(text, "\r\n", "\n")), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, text)
}
