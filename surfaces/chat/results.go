package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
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
	pics  *pictures  // nil shows no images
	draws *drawings  // nil draws no diagrams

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
	s.pics.ready()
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
	// The lock is not held while it draws, since a picture can take a while and
	// the keyboard's goroutine sets the width. Only this function adds results,
	// and it runs on one goroutine.
	s.mu.Lock()
	n := len(s.kept) + 1
	s.mu.Unlock()
	ref, start := offloaded(res)
	text, more := s.render(context.Background(), n, start, previewLines, false)
	s.mu.Lock()
	defer s.mu.Unlock()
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
	text, _ := s.render(ctx, n, res, math.MaxInt, true)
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

// render draws result n in about limit lines. more is true when it left some
// out. download lets it get files from a server (fileLinks.address).
func (s *results) render(ctx context.Context, n int, res *core.ToolResult, limit int, download bool) (text string, more bool) {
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
		case p.kind == svgKind && s.draws.can("svg"):
			drawn = s.svg(ctx, n, p, download)
		case p.isFile() || p.text == "":
			drawn = s.file(ctx, n, p, download)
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
	text, more := s.start(text, limit, s.columns())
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
func (s *results) start(text string, limit, width int) (string, bool) {
	if limit > math.MaxInt/2 {
		return text, false
	}
	lines := strings.Split(text, "\n")
	rows := func(line string) int { return max(1, (ansi.StringWidth(line)+width-1)/width) }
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
				out = append(out, ansi.Truncate(l, limit*width, "…"))
			}
			break
		} else {
			limit -= h
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n"), true
}

func (s *results) columns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.width
}

// file says what a file is, shows it when it is a picture, and says where to
// open it.
func (s *results) file(ctx context.Context, n int, p part, download bool) string {
	out := s.dim(describe(p))
	if s.files == nil || !p.isFile() {
		return out
	}
	if s.pics != nil && strings.HasPrefix(p.kind, "image/") && p.size <= maxPictureBytes {
		if raw, err := s.files.read(ctx, p); err == nil {
			// It is here now, so its link can be the saved file.
			download = true
			if cells := s.picture(raw, download); cells != "" {
				out += "\n" + cells
			}
		}
	}
	addr, err := s.files.address(ctx, p, download)
	switch {
	case errors.Is(err, errOnShow):
		return out + s.dim(fmt.Sprintf(" · /show %d gets it", n))
	case err != nil:
		return out + s.dim(": it can't be opened: "+clean(err.Error()))
	}
	return out + "\n" + s.hyperlink(addr)
}

// picture returns raw as text cells, or "" when the terminal can't show it.
func (s *results) picture(raw []byte, whole bool) string {
	if s.pics == nil || !s.color {
		return ""
	}
	rows := previewRows
	if whole {
		rows = wholeRows
	}
	cells, err := s.pics.cells(agent.BlobHash(raw), raw, s.columns(), rows)
	if err != nil {
		return ""
	}
	return cells
}

const svgKind = "image/svg+xml"

// svg draws an SVG, and links to the picture and to its source.
func (s *results) svg(ctx context.Context, n int, p part, whole bool) string {
	about := s.dim(describe(p))
	source := []byte(p.text)
	if s.files == nil {
		return about
	}
	if p.isFile() {
		if p.size > maxPictureBytes {
			return s.file(ctx, n, p, whole)
		}
		var err error
		if source, err = s.files.read(ctx, p); err != nil {
			return about + s.dim(": it can't be opened: "+clean(err.Error()))
		}
	} else {
		p = textPart(svgKind, string(source))
	}
	shown, links := s.drawing(ctx, "svg", string(source), p, whole)
	return strings.TrimRight(about+"\n"+shown, "\n") + "\n" + links
}

// textPart is a source as a file.
func textPart(kind, text string) part {
	return part{kind: kind, data: base64.StdEncoding.EncodeToString([]byte(text)), size: int64(len(text))}
}

// drawing draws source. shown is the picture in cells, and is "" when it
// couldn't be drawn or this terminal can't show it. links has the lines with
// the picture's address and the source's, or why there is no picture.
func (s *results) drawing(ctx context.Context, lang, source string, src part, whole bool) (shown, links string) {
	var lines []string
	png, err := s.draws.draw(ctx, lang, source)
	if err != nil {
		lines = append(lines, s.dim("it can't be drawn: "+clean(err.Error())))
	} else {
		shown = s.picture(png, whole)
		lines = append(lines, s.address(ctx, "picture", part{kind: "image/png", data: base64.StdEncoding.EncodeToString(png)}))
	}
	return shown, strings.Join(append(lines, s.address(ctx, "source", src)), "\n")
}

func (s *results) address(ctx context.Context, label string, p part) string {
	addr, err := s.files.address(ctx, p, true)
	if err != nil {
		return s.dim(label + ": it can't be opened: " + clean(err.Error()))
	}
	return s.dim(label+" ") + s.hyperlink(addr)
}

// block finds a whole fenced block of a reply. The language is its first word.
var block = regexp.MustCompile("(?ms)^```[ \\t]*(\\w+)[^\\n]*\\n(.*?)^```[ \\t]*$\\n?")

// prose renders a reply's markdown with render, and draws the diagrams in it. A
// diagram takes the place of its source when this terminal shows pictures.
func (s *results) prose(text string, render func(string) string) string {
	if s.draws == nil || s.files == nil {
		return render(text)
	}
	var out []string
	add := func(t string) {
		if strings.TrimSpace(t) != "" {
			out = append(out, strings.TrimRight(t, "\n"))
		}
	}
	from := 0
	for _, m := range block.FindAllStringSubmatchIndex(text, -1) {
		lang, source := strings.ToLower(text[m[2]:m[3]]), text[m[4]:m[5]]
		if !s.draws.can(lang) || len(source) > tooLong {
			continue
		}
		shown, links := s.drawing(context.Background(), lang, source, textPart("text/plain", source), true)
		if shown == "" {
			add(render(text[from:m[1]])) // the source stays
		} else {
			if before := text[from:m[0]]; strings.TrimSpace(before) != "" {
				add(render(before))
			}
			add(shown)
		}
		add(links)
		from = m[1]
	}
	if from == 0 {
		return render(text)
	}
	if rest := text[from:]; strings.TrimSpace(rest) != "" {
		add(render(rest))
	}
	return strings.Join(out, "\n")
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
