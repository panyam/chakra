package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"rsc.io/qr"

	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
)

// shareMsg has the links that /share shows.
type shareMsg struct {
	links *webv1.GetSessionLinksResponse
}

// notShared is /share's answer without --connect.
const notShared = "This session runs inside this terminal, so no other device can open it. Start a server with agentweb, then attach to it with agentchat --connect http://localhost:8090."

// isShare reports whether line is /share. This terminal runs it itself,
// because the answer depends on the address it is connected to.
func isShare(line string) bool {
	name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	return name == "/share"
}

// shareText shows a link and a QR code for each of r's addresses, on a screen
// of cols by rows. A screen too small for a whole code gets only the links,
// because a phone can't scan part of one.
func shareText(r *webv1.GetSessionLinksResponse, cols, rows int) string {
	links := r.GetLinks()
	if len(links) == 0 {
		return "Only this machine can open this server. Start it on every interface, as in agentweb --addr :8090, or give its public address with --public-url."
	}
	color := lipgloss.ColorProfile() != termenv.Ascii
	var b strings.Builder
	b.WriteString("Open this session on another device:\n")
	public := false
	codes := make([][]string, 0, len(links))
	needCols, needRows := 0, 0
	for i, l := range links {
		where := "your network"
		if l.GetReach() == webv1.LinkReach_LINK_REACH_PUBLIC {
			where, public = "public", true
		}
		fmt.Fprintf(&b, "  %d  %s  (%s)\n", i+1, printable(l.GetUrl()), where)
		code := qrLines(l.GetUrl(), color)
		if code == nil {
			continue
		}
		width := lipgloss.Width(code[0])
		needCols, needRows = max(needCols, width), max(needRows, len(code)+1)
		label := fmt.Sprintf("%-*d", width, i+1)
		codes = append(codes, append([]string{label}, code...))
	}
	b.WriteString("\n")
	if needCols > cols || needRows > rows {
		fmt.Fprintf(&b, "The QR codes need a window of %d by %d.\n\n", needCols, needRows)
	} else {
		b.WriteString(sideBySide(codes, cols))
	}
	switch {
	case r.GetTokenRequired():
		b.WriteString("The page asks for the server's access token. The links don't contain it.")
	case public:
		b.WriteString("Anyone who has a link controls this session, and a public one works from anywhere. There is no sign-in.")
	default:
		b.WriteString("Anyone on your network who has a link controls this session.")
	}
	return b.String()
}

// sideBySide puts as many blocks on a line as fit in cols.
func sideBySide(blocks [][]string, cols int) string {
	const gap = "   "
	var b strings.Builder
	for len(blocks) > 0 {
		n, width := 1, lipgloss.Width(blocks[0][0])
		for n < len(blocks) && width+len(gap)+lipgloss.Width(blocks[n][0]) <= cols {
			width += len(gap) + lipgloss.Width(blocks[n][0])
			n++
		}
		height := 0
		for _, bl := range blocks[:n] {
			height = max(height, len(bl))
		}
		for y := range height {
			for i, bl := range blocks[:n] {
				if i > 0 {
					b.WriteString(gap)
				}
				if y < len(bl) {
					b.WriteString(bl[y])
				} else {
					b.WriteString(strings.Repeat(" ", lipgloss.Width(bl[0])))
				}
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
		blocks = blocks[n:]
	}
	return b.String()
}

// qrMargin is the light border that a scanner needs, in modules.
const qrMargin = 2

// qrLines draws text as a QR code, two modules to a character cell. In color
// it is black on white, whatever the terminal's theme. Without color the
// terminal's own text color stands for the light modules, so on a light theme
// the code is inverted, which most phones can read. It returns nil for text
// that doesn't fit in a code.
func qrLines(text string, color bool) []string {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil
	}
	light := func(x, y int) bool { return !code.Black(x, y) }
	var out []string
	for y := -qrMargin; y < code.Size+qrMargin; y += 2 {
		var b strings.Builder
		for x := -qrMargin; x < code.Size+qrMargin; x++ {
			// The last row can have no lower half, and is then a margin.
			switch up, down := light(x, y), light(x, y+1); {
			case up && down:
				b.WriteString("█")
			case up:
				b.WriteString("▀")
			case down:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		line := b.String()
		if color {
			line = "\x1b[38;5;231;48;5;16m" + line + "\x1b[0m"
		}
		out = append(out, line)
	}
	return out
}
