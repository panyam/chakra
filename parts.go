package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// Part types. A Part's Type is one of these.
const (
	PartImage = "image"
	PartAudio = "audio"
)

// Part is one image or audio clip in a Message (#489). It is the
// model-facing form of an MCP image or audio content item. Resource links
// and embedded text resources become lines in Message.Text instead, since
// every wire carries text.
type Part struct {
	// Type is PartImage or PartAudio.
	Type string `json:"type"`
	// MimeType is the media type, such as image/png or audio/wav.
	MimeType string `json:"mimeType,omitempty"`
	// Data is the content, base64-encoded, as MCP sends it.
	Data string `json:"data"`
}

// Size returns the decoded size of p's data in bytes, estimated from the
// base64 length.
func (p Part) Size() int {
	n := len(strings.TrimRight(p.Data, "="))
	return n * 3 / 4
}

// PartNote returns the line a provider sends in place of a part it can't
// carry, such as "[image/png, 12 KB: not sent, this connection takes no
// images]". why says why it wasn't sent. The model reads the note, so it
// can tell the user what it couldn't see rather than guess.
func PartNote(p Part, why string) string {
	kind := p.MimeType
	if kind == "" {
		kind = p.Type
	}
	return fmt.Sprintf("[%s, %s: not sent, %s]", kind, humanSize(p.Size()), why)
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// toolResultContent turns a tool result into what the model gets: its text
// and its parts. Text items join with newlines. Image and audio items become
// parts. A resource link becomes a line with its URI, so the model can name
// or read it. An embedded resource is inlined under its URI when it is text,
// becomes a part when it is an image or audio blob, and becomes a note
// otherwise. With no text, the text falls back to the structured content as
// JSON, and with nothing at all to "(empty result)", so the model always
// gets something.
func toolResultContent(res *core.ToolResult) (string, []Part) {
	var lines []string
	var parts []Part
	media := func(typ, mime, data string) {
		parts = append(parts, Part{Type: typ, MimeType: mime, Data: data})
	}
	for _, c := range res.Content {
		switch c.Type {
		case "text":
			if c.Text != "" {
				lines = append(lines, c.Text)
			}
		case PartImage, PartAudio:
			if c.Data != "" {
				media(c.Type, c.MimeType, c.Data)
			}
		case "resource_link":
			lines = append(lines, linkLine(c))
		case "resource":
			if r := c.Resource; r != nil {
				switch kind := mediaKind(r.MimeType); {
				case r.Text != "":
					lines = append(lines, fmt.Sprintf("resource %s:\n%s", r.URI, r.Text))
				case r.Blob != "" && kind != "":
					media(kind, r.MimeType, r.Blob)
				case r.Blob != "":
					lines = append(lines, PartNote(Part{MimeType: r.MimeType, Data: r.Blob}, "embedded resource "+r.URI+" is binary"))
				}
			}
		default:
			lines = append(lines, fmt.Sprintf("[%s content: not sent, the host doesn't read this type]", c.Type))
		}
	}
	if len(lines) > 0 {
		return strings.Join(lines, "\n"), parts
	}
	if res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			return string(raw), parts
		}
	}
	if len(parts) > 0 {
		return "", parts
	}
	return "(empty result)", nil
}

// toolResultText is toolResultContent for a path that carries only text,
// such as offloading and the repeat cache. Each part becomes a note, so
// nothing drops silently.
func toolResultText(res *core.ToolResult) string {
	text, parts := toolResultContent(res)
	return WithPartNotes(text, parts, "this path carries text only")
}

// WithPartNotes returns text with a PartNote line for each part, for a
// provider that sends none of them. why goes in each note.
func WithPartNotes(text string, parts []Part, why string) string {
	if len(parts) == 0 {
		return text
	}
	lines := make([]string, 0, len(parts)+1)
	if text != "" {
		lines = append(lines, text)
	}
	for _, p := range parts {
		lines = append(lines, PartNote(p, why))
	}
	return strings.Join(lines, "\n")
}

// SplitParts divides parts into the ones whose Type is in media and the
// rest. A provider sends the first and notes the second.
func SplitParts(parts []Part, media []string) (sent, dropped []Part) {
	for _, p := range parts {
		if slices.Contains(media, p.Type) {
			sent = append(sent, p)
		} else {
			dropped = append(dropped, p)
		}
	}
	return sent, dropped
}

// mediaKind maps a MIME type to PartImage or PartAudio, or "" for neither.
func mediaKind(mime string) string {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return PartImage
	case strings.HasPrefix(mime, "audio/"):
		return PartAudio
	}
	return ""
}

// linkLine words a resource_link item: its URI, then its title or name,
// then its description.
func linkLine(c core.Content) string {
	line := "resource link: " + c.URI
	name := c.Title
	if name == "" {
		name = c.Name
	}
	if name != "" {
		line += " (" + name + ")"
	}
	if c.MimeType != "" {
		line += " [" + c.MimeType + "]"
	}
	if c.Description != "" {
		line += ": " + c.Description
	}
	return line
}
