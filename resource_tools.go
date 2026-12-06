package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// Names of the tools WithResourceTools adds to a ClientSource.
const (
	ToolListResources = "list_resources"
	ToolReadResource  = "read_resource"
	ToolListPrompts   = "list_prompts"
	ToolGetPrompt     = "get_prompt"
)

// WithResourceTools offers the server's resources and prompts to the model
// as four read-only tools: list_resources, read_resource, list_prompts and
// get_prompt. Tools asks the server on every call whether it has any
// resources or prompts, the same way it lists the server's tools, and
// offers a pair only when the answer is yes. A server tool with the same
// name wins over the one added here.
//
// read_resource returns the contents as embedded resources, so they reach
// the model like a tool result's: text as text, an image as a Part, and
// other binary data as a note.
//
// allow, when non-nil, decides which URIs the model may see and read. A
// host uses it to keep skill files behind load_skill's approval.
func WithResourceTools(allow func(uri string) bool) ClientSourceOption {
	return func(s *ClientSource) { s.res = &resourceTools{allow: allow} }
}

type resourceTools struct {
	allow func(uri string) bool
}

func (r *resourceTools) allowed(uri string) bool { return r.allow == nil || r.allow(uri) }

// defs returns the tools to offer, after asking the server what it has.
// A failed probe means the server has none of that kind, and offers none.
func (s *ClientSource) resourceDefs(ctx context.Context) []core.ToolDef {
	var defs []core.ToolDef
	if s.hasResources(ctx) {
		defs = append(defs,
			readOnlyDef(ToolListResources, "List this server's resources and resource templates: each line gives a URI you can pass to read_resource, with its name, MIME type and description.", nil, nil),
			readOnlyDef(ToolReadResource, "Read one of this server's resources by URI, as list_resources gives it, or a URI you built from one of its templates.",
				map[string]any{"uri": map[string]any{"type": "string", "description": "The resource's URI."}}, []string{"uri"}))
	}
	if s.hasPrompts(ctx) {
		defs = append(defs,
			readOnlyDef(ToolListPrompts, "List this server's prompts, with their arguments. Pass a prompt's name to get_prompt.", nil, nil),
			readOnlyDef(ToolGetPrompt, "Get one of this server's prompts by name, filled in with its arguments. Returns the prompt's messages.",
				map[string]any{
					"name":      map[string]any{"type": "string", "description": "The prompt's name, as list_prompts gives it."},
					"arguments": map[string]any{"type": "object", "description": "The prompt's arguments by name, as strings.", "additionalProperties": map[string]any{"type": "string"}},
				}, []string{"name"}))
	}
	return defs
}

func readOnlyDef(name, desc string, props map[string]any, required []string) core.ToolDef {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return core.ToolDef{Name: name, Description: desc, InputSchema: schema, Annotations: map[string]any{"readOnlyHint": true}}
}

func (s *ClientSource) hasResources(ctx context.Context) bool {
	if page, err := s.c.ListResourcesPage(ctx, ""); err == nil {
		for _, r := range page.Resources {
			if s.res.allowed(r.URI) {
				return true
			}
		}
		if page.NextCursor != "" {
			return true
		}
	}
	page, err := s.c.ListResourceTemplatesPage(ctx, "")
	return err == nil && (len(page.ResourceTemplates) > 0 || page.NextCursor != "")
}

func (s *ClientSource) hasPrompts(ctx context.Context) bool {
	page, err := s.c.ListPromptsPage(ctx, "")
	return err == nil && (len(page.Prompts) > 0 || page.NextCursor != "")
}

// callResourceTool runs one of the tools WithResourceTools adds. A server
// error comes back as an IsError result, so the model can see it and try
// another URI or name.
func (s *ClientSource) callResourceTool(ctx context.Context, name string, args map[string]any) *core.ToolResult {
	text, res, err := s.runResourceTool(ctx, name, args)
	switch {
	case err != nil:
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: err.Error()}}, IsError: true}
	case res != nil:
		return res
	default:
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: text}}}
	}
}

func (s *ClientSource) runResourceTool(ctx context.Context, name string, args map[string]any) (string, *core.ToolResult, error) {
	switch name {
	case ToolListResources:
		return s.listResources(ctx)
	case ToolReadResource:
		uri, _ := args["uri"].(string)
		if uri == "" {
			return "", nil, fmt.Errorf("read_resource needs a uri")
		}
		if !s.res.allowed(uri) {
			return "", nil, fmt.Errorf("%s is not readable here", uri)
		}
		rr, err := s.c.ReadResourceFull(ctx, uri)
		if err != nil {
			return "", nil, err
		}
		return "", resourceResult(rr), nil
	case ToolListPrompts:
		return s.listPrompts(ctx)
	default:
		pname, _ := args["name"].(string)
		if pname == "" {
			return "", nil, fmt.Errorf("get_prompt needs a name")
		}
		pr, err := s.c.GetPromptWith(ctx, pname, promptArgs(args["arguments"]))
		if err != nil {
			return "", nil, err
		}
		return "", promptResult(pr), nil
	}
}

func (s *ClientSource) listResources(ctx context.Context) (string, *core.ToolResult, error) {
	rs, err := s.c.ListResources(ctx)
	if err != nil {
		return "", nil, err
	}
	ts, _ := s.c.ListResourceTemplates(ctx)
	var lines []string
	for _, r := range rs {
		if s.res.allowed(r.URI) {
			lines = append(lines, describe(r.URI, r.Title, r.Name, r.MimeType, r.Description))
		}
	}
	for _, t := range ts {
		lines = append(lines, "template "+describe(t.URITemplate, t.Title, t.Name, t.MimeType, t.Description))
	}
	if len(lines) == 0 {
		return "no resources", nil, nil
	}
	return strings.Join(lines, "\n"), nil, nil
}

func (s *ClientSource) listPrompts(ctx context.Context) (string, *core.ToolResult, error) {
	ps, err := s.c.ListPrompts(ctx)
	if err != nil {
		return "", nil, err
	}
	if len(ps) == 0 {
		return "no prompts", nil, nil
	}
	var b strings.Builder
	for i, p := range ps {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(describe(p.Name, p.Title, "", "", p.Description))
		for _, a := range p.Arguments {
			req := "optional"
			if a.Required {
				req = "required"
			}
			fmt.Fprintf(&b, "\n  argument %s (%s)", a.Name, req)
			if a.Description != "" {
				b.WriteString(": " + a.Description)
			}
		}
	}
	return b.String(), nil, nil
}

func describe(id, title, name, mime, desc string) string {
	line := id
	if title == "" {
		title = name
	}
	if title != "" && title != id {
		line += " (" + title + ")"
	}
	if mime != "" {
		line += " [" + mime + "]"
	}
	if desc != "" {
		line += ": " + desc
	}
	return line
}

// resourceResult wraps resources/read contents as embedded resources, the
// shape toolResultContent already reads.
func resourceResult(rr *core.ResourceResult) *core.ToolResult {
	res := &core.ToolResult{}
	for _, c := range rr.Contents {
		res.Content = append(res.Content, core.Content{Type: "resource", Resource: &core.ResourceContent{URI: c.URI, MimeType: c.MimeType, Text: c.Text, Blob: c.Blob}})
	}
	if len(res.Content) == 0 {
		res.Content = []core.Content{{Type: "text", Text: "(empty resource)"}}
	}
	return res
}

// promptResult puts each prompt message's role in front of its content: a
// text message becomes one "role: text" item, and any other content follows
// a "role:" line, so an image keeps its place in the conversation.
func promptResult(pr *core.PromptResult) *core.ToolResult {
	res := &core.ToolResult{}
	if pr.Description != "" {
		res.Content = append(res.Content, core.Content{Type: "text", Text: "prompt: " + pr.Description})
	}
	for _, m := range pr.Messages {
		if m.Content.Type == "text" {
			res.Content = append(res.Content, core.Content{Type: "text", Text: m.Role + ": " + m.Content.Text})
			continue
		}
		res.Content = append(res.Content, core.Content{Type: "text", Text: m.Role + ":"}, m.Content)
	}
	return res
}

// promptArgs reads get_prompt's arguments object. MCP prompt arguments are
// strings, so a model's number or boolean is sent as its JSON text.
func promptArgs(v any) map[string]any {
	in, _ := v.(map[string]any)
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, val := range in {
		if s, ok := val.(string); ok {
			out[k] = s
			continue
		}
		raw, _ := json.Marshal(val)
		out[k] = string(raw)
	}
	return out
}
