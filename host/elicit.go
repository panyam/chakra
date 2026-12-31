package host

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// terminalElicitationUI asks an elicitation's questions as line prompts, through
// AskForm. Input that ends counts as cancel.
func terminalElicitationUI(in *bufio.Reader, out io.Writer) agent.ElicitationUI {
	return func(ctx context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
		fmt.Fprintf(out, "\n? %s\n", PlainQuestion(req.Message))
		form, err := NewAskForm(req)
		if err != nil {
			return core.ElicitationResult{}, err
		}
		for {
			fmt.Fprint(out, form.Prompt())
			line, err := readLine(in)
			if err != nil {
				return core.ElicitationResult{Action: "cancel"}, nil
			}
			res, done, problem := form.Answer(line)
			if done {
				return res, nil
			}
			if problem != "" {
				fmt.Fprintf(out, "  (%s)\n", problem)
			}
		}
	}
}

// AskForm asks an elicitation's questions one line at a time, for a surface
// that reads typed lines. Show the request's message, then show Prompt and
// pass the user's line to Answer until it is done.
//
// The request's schema gives the questions. An enum is a numbered list, a
// boolean is y/n, a number is parsed, and anything else is free text. They come
// in name order, because a JSON object has no order of its own. A URL-mode
// request shows the URL and waits for an empty line. At any question /d
// declines and /c cancels. A form isn't safe for concurrent use.
type AskForm struct {
	req      core.ElicitationRequest
	fields   []property
	required map[string]bool
	content  map[string]any
	at       int
}

// NewAskForm returns an error when the request's schema isn't valid JSON.
func NewAskForm(req core.ElicitationRequest) (*AskForm, error) {
	f := &AskForm{req: req, content: map[string]any{}}
	if req.Mode == "url" {
		return f, nil
	}
	var err error
	f.fields, f.required, err = parseSchema(req.RequestedSchema)
	return f, err
}

// Prompt is the current question. It can have several lines, and it ends where
// the user types.
func (f *AskForm) Prompt() string {
	switch {
	case f.req.Mode == "url":
		return fmt.Sprintf("  open: %s\n  press enter when done (/d decline, /c cancel): ", f.req.URL)
	case len(f.fields) == 0:
		return "  accept? (y/n, /c cancel): "
	}
	p := f.fields[f.at]
	label := orDefault(p.title, p.name)
	switch {
	case len(p.enum) > 0:
		var b strings.Builder
		for i, opt := range p.enum {
			fmt.Fprintf(&b, "  %d) %s\n", i+1, opt)
		}
		fmt.Fprintf(&b, "  %s (1-%d): ", label, len(p.enum))
		return b.String()
	case p.typ == "boolean":
		return fmt.Sprintf("  %s (y/n): ", label)
	default:
		return fmt.Sprintf("  %s (%s): ", label, orDefault(p.typ, "text"))
	}
}

// Answer takes the line the user typed for the current question. done means the
// form is finished and res is the answer to send. Otherwise the next Prompt
// follows, and a problem says why the same question comes again.
func (f *AskForm) Answer(line string) (res core.ElicitationResult, done bool, problem string) {
	line = strings.TrimSpace(line)
	if action, ok := controlAction(line); ok {
		return core.ElicitationResult{Action: action}, true, ""
	}
	if f.req.Mode == "url" {
		return core.ElicitationResult{Action: "accept"}, true, ""
	}
	if len(f.fields) == 0 {
		yes, ok := yesNo(line)
		switch {
		case !ok:
			return res, false, "y or n"
		case yes:
			return core.ElicitationResult{Action: "accept"}, true, ""
		}
		return core.ElicitationResult{Action: "decline"}, true, ""
	}
	p := f.fields[f.at]
	if line == "" && f.required[p.name] {
		return res, false, "required"
	}
	if line != "" {
		value, problem := p.parse(line)
		if problem != "" {
			return res, false, problem
		}
		f.content[p.name] = value
		if value == false && p.name == "confirm" && f.at+1 < len(f.fields) {
			// The rest of the form is about a call that won't run.
			return core.ElicitationResult{Action: "decline"}, true, ""
		}
	}
	if f.at++; f.at < len(f.fields) {
		return res, false, ""
	}
	return core.ElicitationResult{Action: "accept", Content: f.content}, true, ""
}

type property struct {
	name  string
	typ   string
	enum  []string
	title string
}

func parseSchema(raw json.RawMessage) ([]property, map[string]bool, error) {
	required := map[string]bool{}
	if len(raw) == 0 {
		return nil, required, nil
	}
	var schema struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Enum  []any  `json:"enum"`
			Title string `json:"title"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, nil, fmt.Errorf("agentchat: bad requestedSchema: %w", err)
	}
	for _, r := range schema.Required {
		required[r] = true
	}
	names := make([]string, 0, len(schema.Properties))
	for name := range schema.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	props := make([]property, 0, len(names))
	for _, name := range names {
		p := schema.Properties[name]
		prop := property{name: name, typ: p.Type, title: p.Title}
		for _, e := range p.Enum {
			prop.enum = append(prop.enum, fmt.Sprint(e))
		}
		props = append(props, prop)
	}
	return props, required, nil
}

// parse reads the user's non-empty line as the property's value, or says what is
// wrong with it.
func (p property) parse(line string) (value any, problem string) {
	switch {
	case len(p.enum) > 0:
		idx, err := strconv.Atoi(line)
		if err != nil || idx < 1 || idx > len(p.enum) {
			return nil, "pick a listed number"
		}
		return p.enum[idx-1], ""
	case p.typ == "boolean":
		yes, ok := yesNo(line)
		if !ok {
			return nil, "y or n"
		}
		return yes, ""
	case p.typ == "number" || p.typ == "integer":
		n, err := strconv.ParseFloat(line, 64)
		if err != nil {
			return nil, "not a number"
		}
		if p.typ == "integer" {
			return int(n), ""
		}
		return n, ""
	default:
		return line, ""
	}
}

// yesNo reads a boolean answer. The user may be typing a message when the
// question appears, so any other text asks again and never counts as an answer.
func yesNo(line string) (yes, ok bool) {
	switch strings.ToLower(line) {
	case "y", "yes":
		return true, true
	case "n", "no":
		return false, true
	}
	return false, false
}

func controlAction(line string) (string, bool) {
	switch strings.TrimSpace(line) {
	case "/d":
		return "decline", true
	case "/c":
		return "cancel", true
	}
	return "", false
}

func readLine(in *bufio.Reader) (string, error) {
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
