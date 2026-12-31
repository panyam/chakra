package main

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// This file decides what kind of thing a tool returned. The web view has the
// same rules in surfaces/web/ts/src/view/content.ts, and
// surfaces/web/ts/test/results.json has the examples that both must agree on.

// part is one item of a tool's result.
type part struct {
	// kind is the MIME type in lower case, without parameters. It is
	// "resource_link" for a link to a resource, and "" when the tool gave none.
	kind string
	// text is set for text. A file has data, in base64, or the hash of a file
	// that the session keeps.
	text string
	data string
	hash string
	size int64
	name string
	uri  string
}

const linkKind = "resource_link"

func (p part) isFile() bool { return p.data != "" || p.hash != "" }

func mimeOf(s string) string {
	s, _, _ = strings.Cut(s, ";")
	return strings.ToLower(strings.TrimSpace(s))
}

// resultParts reads a result. Structured content counts only when there is no
// text, since most tools put the same thing in both.
func resultParts(r *core.ToolResult) []part {
	if r == nil {
		return nil
	}
	var parts []part
	hasText := false
	text := func(mime, s, uri string) {
		if s == "" {
			return
		}
		p := part{kind: mimeOf(mime), text: s, uri: uri}
		if p.kind == "" && isJSON(s) {
			p.kind = "application/json"
		}
		hasText = true
		parts = append(parts, p)
	}
	file := func(kind, data, name, uri string) {
		p := part{kind: kind, name: name, uri: uri}
		if hash, size, ok := agent.ParseBlobData(data); ok {
			p.hash, p.size = hash, size
		} else {
			p.data, p.size = data, int64(base64.StdEncoding.DecodedLen(len(data))-strings.Count(data, "="))
		}
		parts = append(parts, p)
	}
	for _, c := range r.Content {
		name := c.Title
		if name == "" {
			name = c.Name
		}
		switch c.Type {
		case "text":
			text(c.MimeType, c.Text, "")
		case "resource":
			if c.Resource == nil {
				continue
			}
			if c.Resource.Text != "" {
				text(c.Resource.MimeType, c.Resource.Text, c.Resource.URI)
			} else if c.Resource.Blob != "" {
				file(mimeOf(c.Resource.MimeType), c.Resource.Blob, "", c.Resource.URI)
			}
		case linkKind:
			hasText = hasText || c.Description != ""
			parts = append(parts, part{kind: linkKind, uri: c.URI, name: name, text: c.Description})
		default:
			kind := mimeOf(c.MimeType)
			if kind == "" {
				kind = c.Type
			}
			file(kind, c.Data, name, "")
		}
	}
	if r.StructuredContent != nil && !hasText {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if enc.Encode(r.StructuredContent) == nil {
			parts = append(parts, part{kind: "application/json", text: strings.TrimSpace(b.String())})
		}
	}
	return parts
}

// tooLong is the size of a text that is shown as it is, without a check for
// JSON.
const tooLong = 1_000_000

// isJSON is true for a whole object or list. A bare number or string is more
// likely to be plain text.
func isJSON(s string) bool {
	t := strings.TrimLeft(s, " \t\r\n")
	return len(s) <= tooLong && t != "" && (t[0] == '{' || t[0] == '[') && json.Valid([]byte(s))
}

// languages has the code language of each MIME type that is code. HTML isn't
// here, and shows as plain text.
var languages = map[string]string{
	"text/x-diff": "diff", "text/x-patch": "diff", "application/x-patch": "diff",
	"text/css": "css", "text/x-go": "go", "text/x-java": "java", "text/x-rust": "rust", "text/x-c": "c", "text/x-c++": "cpp",
	"text/javascript": "js", "application/javascript": "js", "text/typescript": "ts", "application/typescript": "ts", "text/x-typescript": "ts",
	"text/x-python": "python", "application/x-python": "python", "text/x-sh": "sh", "application/x-sh": "sh", "text/x-shellscript": "sh",
	"application/sql": "sql", "text/x-sql": "sql", "application/yaml": "yaml", "application/x-yaml": "yaml", "text/yaml": "yaml", "text/x-yaml": "yaml",
	"application/xml": "xml", "text/xml": "xml",
}

var (
	jsonKind     = regexp.MustCompile(`^(application|text)/json$|\+json$`)
	markdownKind = regexp.MustCompile(`^text/(x-)?markdown$`)
)

// language is the part's code language, "markdown", or "" for plain text.
func (p part) language() string {
	switch {
	case jsonKind.MatchString(p.kind):
		return "json"
	case markdownKind.MatchString(p.kind):
		return "markdown"
	case languages[p.kind] != "":
		return languages[p.kind]
	case strings.HasSuffix(p.kind, "+xml"):
		return "xml"
	}
	return ""
}

var (
	stubHead = regexp.MustCompile(`^\[tool result \d+B, stored as (res:[0-9a-f]+)\]\npreview: `)
	stubTail = regexp.MustCompile(`(?m)^(call read_tool_result\(|This is identical to an earlier result stored ).*\n?`)
)

// offloaded reads the text that the host puts in place of a big result. It
// returns the ref of the whole one, and a result with only the preview,
// without the lines that tell the model how to get the rest.
func offloaded(r *core.ToolResult) (ref string, preview *core.ToolResult) {
	ref, ok := agent.OffloadedRef(r)
	if !ok {
		return "", r
	}
	text := strings.TrimSpace(stubTail.ReplaceAllString(stubHead.ReplaceAllString(r.Content[0].Text, ""), ""))
	return ref, &core.ToolResult{IsError: r.IsError, Content: []core.Content{{Type: "text", Text: text}}}
}
