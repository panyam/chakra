package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

// pictures shows images in the terminal, with Kitty's graphics protocol. The
// terminal gets the image once. After that, special characters say which piece
// of it goes in which cell. Those are ordinary text, so an image scrolls, wraps
// and redraws with the lines around it, and bubbletea needs to know nothing.
type pictures struct {
	out  io.Writer
	tmux bool

	mu    sync.Mutex
	open  bool     // the screen is up
	queue []string // images that came before that
	next  int
	sent  map[string]string // the cells of each image, by its hash and size
}

const (
	maxPictureBytes  = 8 << 20
	maxPicturePixels = 40_000_000
	previewRows      = 12 // of a picture in a preview
	wholeRows        = 40
	maxPictureCols   = 100
)

// newPictures returns nil when the terminal can't show images. setting is
// --pictures. getenv is os.Getenv, and passthrough says whether tmux lets image
// data through.
func newPictures(out io.Writer, setting string, getenv func(string) string, passthrough func() bool) *pictures {
	inTmux := getenv("TMUX") != ""
	if setting == "off" || (setting != "on" && !showsImages(getenv)) || (inTmux && !passthrough()) {
		return nil
	}
	// The ids start at random, so another program's images in this terminal
	// aren't replaced.
	return &pictures{out: out, tmux: inTmux, next: rand.IntN(200 * 256), sent: map[string]string{}}
}

// showsImages knows the terminals that draw an image in text cells. WezTerm and
// VS Code show images too, but not that way.
func showsImages(getenv func(string) string) bool {
	if getenv("KITTY_WINDOW_ID") != "" || getenv("GHOSTTY_RESOURCES_DIR") != "" || strings.Contains(getenv("TERM"), "kitty") || strings.Contains(getenv("TERM"), "ghostty") {
		return true
	}
	if getenv("LC_TERMINAL") == "iTerm2" {
		return since(getenv("LC_TERMINAL_VERSION"), 3, 7)
	}
	return getenv("TERM_PROGRAM") == "iTerm.app" && since(getenv("TERM_PROGRAM_VERSION"), 3, 7)
}

func since(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return false
	}
	a, _ := strconv.Atoi(parts[0])
	b, _ := strconv.Atoi(parts[1])
	return a > major || (a == major && b >= minor)
}

// tmuxPassthrough asks tmux for its allow-passthrough option.
func tmuxPassthrough() bool {
	out, err := exec.Command("tmux", "show", "-Apv", "allow-passthrough").Output()
	v := strings.TrimSpace(string(out))
	return err == nil && (v == "on" || v == "all")
}

// ready says that the program has its screen. An image sent before that would
// be lost, since the full screen has images of its own.
func (p *pictures) ready() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open = true
	for _, s := range p.queue {
		_, _ = io.WriteString(p.out, s)
	}
	p.queue = nil
}

var errPicture = errors.New("the terminal can't show it")

// cells returns raw as lines of text, at most cols wide and rows high.
func (p *pictures) cells(hash string, raw []byte, cols, rows int) (string, error) {
	conf, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || len(raw) > maxPictureBytes || conf.Width < 1 || conf.Height < 1 || conf.Width > maxPicturePixels/conf.Height {
		return "", errPicture
	}
	cols, rows = pictureSize(conf.Width, conf.Height, min(cols, maxPictureCols), rows)

	p.mu.Lock()
	defer p.mu.Unlock()
	key := fmt.Sprintf("%s %dx%d", hash, cols, rows)
	if text, ok := p.sent[key]; ok {
		return text, nil
	}
	if format != "png" {
		im, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return "", errPicture
		}
		var b bytes.Buffer
		if err := png.Encode(&b, im); err != nil {
			return "", errPicture
		}
		raw = b.Bytes()
	}
	// The low byte of an id is a color of the text, and the high byte is a mark
	// on each character. A color above 15 isn't one that a theme changes.
	low, high := 16+p.next%240, 1+(p.next/240)%200
	p.next++
	p.send(p.transmission(raw, high<<24|low, cols, rows))
	text := pictureText(low, high, cols, rows)
	p.sent[key] = text
	return text, nil
}

func (p *pictures) send(s string) {
	if !p.open {
		p.queue = append(p.queue, s)
		return
	}
	// One write, so it can't end up inside something that bubbletea writes.
	_, _ = io.WriteString(p.out, s)
}

func (p *pictures) transmission(raw []byte, id, cols, rows int) string {
	data := base64.StdEncoding.EncodeToString(raw)
	opts := []string{"a=T", "U=1", "f=100", "q=2", fmt.Sprintf("i=%d", id), fmt.Sprintf("c=%d", cols), fmt.Sprintf("r=%d", rows)}
	var b strings.Builder
	for data != "" {
		n := min(kitty.MaxChunkSize, len(data))
		more := "m=0"
		if n < len(data) {
			more = "m=1"
		}
		seq := ansi.KittyGraphics([]byte(data[:n]), append(opts, more)...)
		if p.tmux {
			seq = ansi.TmuxPassthrough(seq)
		}
		b.WriteString(seq)
		data, opts = data[n:], []string{"q=2"}
	}
	return b.String()
}

func pictureText(low, high, cols, rows int) string {
	lines := make([]string, rows)
	for r := range lines {
		var b strings.Builder
		fmt.Fprintf(&b, "\x1b[38;5;%dm", low)
		for c := range cols {
			b.WriteRune(kitty.Placeholder)
			b.WriteRune(kitty.Diacritic(r))
			b.WriteRune(kitty.Diacritic(c))
			b.WriteRune(kitty.Diacritic(high))
		}
		b.WriteString("\x1b[39m")
		lines[r] = b.String()
	}
	return strings.Join(lines, "\n")
}

// pictureSize fits w by h pixels in cells, and takes a cell as 9 by 18 pixels.
// A small picture isn't made bigger.
func pictureSize(w, h, maxCols, maxRows int) (cols, rows int) {
	k := min(1, float64(maxCols*9)/float64(w), float64(maxRows*18)/float64(h))
	up := func(n float64, most int) int { return max(1, min(most, int(n+0.999))) }
	return up(float64(w)*k/9, maxCols), up(float64(h)*k/18, maxRows)
}
