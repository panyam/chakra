package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

const pngPixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

func resourceServer(name string) *server.Server {
	srv := server.NewServer(core.ServerInfo{Name: name, Version: "0.1.0"})
	text := func(uri, mime, body string) core.ResourceHandler {
		return func(core.ResourceContext, core.ResourceRequest) (core.ResourceResult, error) {
			return core.ResourceResult{Contents: []core.ResourceReadContent{{URI: uri, MimeType: mime, Text: body}}}, nil
		}
	}
	srv.RegisterResource(core.ResourceDef{URI: "notes://today", Name: "today", MimeType: "text/plain", Description: "Today's note"}, text("notes://today", "text/plain", "buy milk"))
	srv.RegisterResource(core.ResourceDef{URI: "skill://pdf/SKILL.md", Name: "pdf skill"}, text("skill://pdf/SKILL.md", "text/markdown", "secret steps"))
	srv.RegisterResource(core.ResourceDef{URI: "img://dot", Name: "dot", MimeType: "image/png"},
		func(core.ResourceContext, core.ResourceRequest) (core.ResourceResult, error) {
			return core.ResourceResult{Contents: []core.ResourceReadContent{{URI: "img://dot", MimeType: "image/png", Blob: pngPixel}}}, nil
		})
	srv.RegisterResource(core.ResourceDef{URI: "bin://blob", Name: "blob", MimeType: "application/zip"},
		func(core.ResourceContext, core.ResourceRequest) (core.ResourceResult, error) {
			return core.ResourceResult{Contents: []core.ResourceReadContent{{URI: "bin://blob", MimeType: "application/zip", Blob: "UEsDBA=="}}}, nil
		})
	srv.RegisterResourceTemplate(core.ResourceTemplate{URITemplate: "notes://day/{date}", Name: "day note"},
		func(_ core.ResourceContext, uri string, p map[string]string) (core.ResourceResult, error) {
			return core.ResourceResult{Contents: []core.ResourceReadContent{{URI: uri, Text: "note for " + p["date"]}}}, nil
		})
	srv.RegisterPrompt(core.PromptDef{Name: "greet", Description: "Greet someone", Arguments: []core.PromptArgument{{Name: "who", Required: true}}},
		func(_ core.PromptContext, req core.PromptRequest) (core.PromptResponse, error) {
			who, _ := req.Arguments["who"].(string)
			return core.PromptResult{Messages: []core.PromptMessage{
				{Role: "user", Content: core.Content{Type: "text", Text: "Say hello to " + who}},
				{Role: "user", Content: core.Content{Type: "image", MimeType: "image/png", Data: pngPixel}},
			}}, nil
		})
	return srv
}

func resourceSource(t *testing.T, srv *server.Server, allow func(string) bool) *ClientSource {
	t.Helper()
	return NewClientSource(connectClient(t, startServer(t, srv).URL), WithResourceTools(allow))
}

func sourceToolNames(t *testing.T, src ToolSource) []string {
	t.Helper()
	defs, err := src.Tools(t.Context())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names
}

func callText(t *testing.T, src ToolSource, name string, args map[string]any) (string, []Part, bool) {
	t.Helper()
	res, err := src.Call(t.Context(), name, args)
	if err != nil {
		t.Fatalf("Call %s: %v", name, err)
	}
	text, parts := toolResultContent(res)
	return text, parts, res.IsError
}

func noSkills(uri string) bool { return !strings.HasPrefix(uri, "skill://") }

func TestResourceToolsAppearOnlyWhenTheServerHasThem(t *testing.T) {
	empty := server.NewServer(core.ServerInfo{Name: "empty", Version: "0.1.0"})
	empty.RegisterTool(core.ToolDef{Name: "ping", InputSchema: map[string]any{"type": "object"}},
		func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
			return core.TextResult("pong"), nil
		})
	if got := sourceToolNames(t, resourceSource(t, empty, nil)); !slices.Equal(got, []string{"ping"}) {
		t.Errorf("tools without resources or prompts = %v, want [ping]", got)
	}

	got := sourceToolNames(t, resourceSource(t, resourceServer("full"), nil))
	want := []string{ToolListResources, ToolReadResource, ToolListPrompts, ToolGetPrompt}
	if !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}

	plain := NewClientSource(connectClient(t, startServer(t, resourceServer("plain")).URL))
	if got := sourceToolNames(t, plain); len(got) != 0 {
		t.Errorf("tools without WithResourceTools = %v, want none", got)
	}
}

func TestResourceToolsAreReadOnly(t *testing.T) {
	defs, err := resourceSource(t, resourceServer("ro"), nil).Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 4 {
		t.Fatalf("got %d tools, want the four resource and prompt tools", len(defs))
	}
	for _, d := range defs {
		if d.Annotations["readOnlyHint"] != true {
			t.Errorf("%s has annotations %v, want readOnlyHint", d.Name, d.Annotations)
		}
	}
}

func TestAServerToolWinsOverAResourceTool(t *testing.T) {
	srv := resourceServer("clash")
	srv.RegisterTool(core.ToolDef{Name: ToolReadResource, InputSchema: map[string]any{"type": "object"}},
		func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
			return core.TextResult("the server's own"), nil
		})
	src := resourceSource(t, srv, nil)
	names := sourceToolNames(t, src)
	if n := strings.Count(strings.Join(names, " "), ToolReadResource); n != 1 {
		t.Errorf("read_resource listed %d times in %v, want once", n, names)
	}
	if text, _, _ := callText(t, src, ToolReadResource, map[string]any{"uri": "notes://today"}); text != "the server's own" {
		t.Errorf("read_resource = %q, want the server's tool", text)
	}
}

func TestListResourcesShowsResourcesAndTemplates(t *testing.T) {
	src := resourceSource(t, resourceServer("list"), noSkills)
	sourceToolNames(t, src)
	text, _, _ := callText(t, src, ToolListResources, nil)
	for _, want := range []string{"notes://today (today) [text/plain]: Today's note", "img://dot (dot) [image/png]", "template notes://day/{date} (day note)"} {
		if !strings.Contains(text, want) {
			t.Errorf("list_resources = %q, want a line %q", text, want)
		}
	}
	if strings.Contains(text, "skill://") {
		t.Errorf("list_resources = %q, want skill files hidden", text)
	}
}

func TestReadResourceDeliversLikeAToolResult(t *testing.T) {
	src := resourceSource(t, resourceServer("read"), noSkills)
	sourceToolNames(t, src)

	if text, _, _ := callText(t, src, ToolReadResource, map[string]any{"uri": "notes://today"}); text != "resource notes://today:\nbuy milk" {
		t.Errorf("text resource = %q", text)
	}
	if text, _, _ := callText(t, src, ToolReadResource, map[string]any{"uri": "notes://day/2026-12-05"}); !strings.Contains(text, "note for 2026-12-05") {
		t.Errorf("templated resource = %q", text)
	}
	text, parts, _ := callText(t, src, ToolReadResource, map[string]any{"uri": "img://dot"})
	if text != "" || len(parts) != 1 || parts[0].Type != PartImage || parts[0].Data != pngPixel {
		t.Errorf("image resource = %q, %+v, want one image part", text, parts)
	}
	if text, parts, _ := callText(t, src, ToolReadResource, map[string]any{"uri": "bin://blob"}); len(parts) != 0 || !strings.Contains(text, "application/zip") || !strings.Contains(text, "not sent") {
		t.Errorf("binary resource = %q, %+v, want a note", text, parts)
	}
}

func TestReadResourceRefusesWhatAllowRejects(t *testing.T) {
	src := resourceSource(t, resourceServer("deny"), noSkills)
	sourceToolNames(t, src)
	text, _, isErr := callText(t, src, ToolReadResource, map[string]any{"uri": "skill://pdf/SKILL.md"})
	if !isErr || strings.Contains(text, "secret") {
		t.Errorf("read of a skill file = %q (error %v), want a refusal", text, isErr)
	}
}

func TestReadResourceErrorReachesTheModel(t *testing.T) {
	src := resourceSource(t, resourceServer("missing"), nil)
	sourceToolNames(t, src)
	if _, _, isErr := callText(t, src, ToolReadResource, map[string]any{"uri": "notes://nope"}); !isErr {
		t.Error("read of an unknown URI: want an IsError result")
	}
}

func TestPromptToolsPassArgumentsAndKeepRoles(t *testing.T) {
	src := resourceSource(t, resourceServer("prompts"), nil)
	sourceToolNames(t, src)
	list, _, _ := callText(t, src, ToolListPrompts, nil)
	if !strings.Contains(list, "greet: Greet someone") || !strings.Contains(list, "argument who (required)") {
		t.Errorf("list_prompts = %q", list)
	}
	text, parts, _ := callText(t, src, ToolGetPrompt, map[string]any{"name": "greet", "arguments": map[string]any{"who": "Ada"}})
	if !strings.HasPrefix(text, "user: Say hello to Ada\nuser:") {
		t.Errorf("get_prompt = %q, want each message after its role", text)
	}
	if len(parts) != 1 || parts[0].Type != PartImage {
		t.Errorf("get_prompt parts = %+v, want the prompt's image", parts)
	}
}

func TestTwoServersQualifyTheirResourceTools(t *testing.T) {
	m := NewMultiSource()
	for _, id := range []string{"docs", "wiki"} {
		if err := m.Add(id, resourceSource(t, resourceServer(id), nil)); err != nil {
			t.Fatal(err)
		}
	}
	names := sourceToolNames(t, m)
	for _, want := range []string{"docs/read_resource", "wiki/read_resource", "docs/get_prompt"} {
		if !slices.Contains(names, want) {
			t.Errorf("tools = %v, want %s", names, want)
		}
	}
	res, err := m.Call(context.Background(), "wiki/read_resource", map[string]any{"uri": "notes://today"})
	if err != nil || res.IsError {
		t.Fatalf("wiki/read_resource: %v %+v", err, res)
	}
}
