package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// png4 is four bytes of base64 data, which decode to 3 bytes.
const png4 = "iVBO"

func TestToolResultContent(t *testing.T) {
	img := core.Content{Type: "image", MimeType: "image/png", Data: png4}
	cases := []struct {
		name      string
		res       core.ToolResult
		wantText  string
		wantParts []Part
	}{
		{"an image alone", core.ToolResult{Content: []core.Content{img}},
			"", []Part{{Type: PartImage, MimeType: "image/png", Data: png4}}},
		{"text and audio", core.ToolResult{Content: []core.Content{{Type: "text", Text: "a clip"}, {Type: "audio", MimeType: "audio/wav", Data: "UklG"}}},
			"a clip", []Part{{Type: PartAudio, MimeType: "audio/wav", Data: "UklG"}}},
		{"a resource link", core.ToolResult{Content: []core.Content{{Type: "resource_link", URI: "file:///r.txt", Name: "r.txt", MimeType: "text/plain", Description: "the report"}}},
			"resource link: file:///r.txt (r.txt) [text/plain]: the report", nil},
		{"an embedded text resource", core.ToolResult{Content: []core.Content{{Type: "resource", Resource: &core.ResourceContent{URI: "mem://a", Text: "alpha"}}}},
			"resource mem://a:\nalpha", nil},
		{"an embedded image resource", core.ToolResult{Content: []core.Content{{Type: "resource", Resource: &core.ResourceContent{URI: "mem://i", MimeType: "image/png", Blob: png4}}}},
			"", []Part{{Type: PartImage, MimeType: "image/png", Data: png4}}},
		{"an embedded binary resource", core.ToolResult{Content: []core.Content{{Type: "resource", Resource: &core.ResourceContent{URI: "mem://z", MimeType: "application/zip", Blob: png4}}}},
			"[application/zip, 3 B: not sent, embedded resource mem://z is binary]", nil},
		{"an image with structured content", core.ToolResult{Content: []core.Content{img}, StructuredContent: map[string]any{"n": 1}},
			`{"n":1}`, []Part{{Type: PartImage, MimeType: "image/png", Data: png4}}},
		{"an unknown type", core.ToolResult{Content: []core.Content{{Type: "hologram"}}},
			"[hologram content: not sent, the host doesn't read this type]", nil},
		{"nothing", core.ToolResult{}, "(empty result)", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, parts := toolResultContent(&c.res)
			if text != c.wantText || !reflect.DeepEqual(parts, c.wantParts) {
				t.Errorf("got %q %+v, want %q %+v", text, parts, c.wantText, c.wantParts)
			}
		})
	}
}

func TestToolResultTextNotesEachPart(t *testing.T) {
	res := core.ToolResult{Content: []core.Content{{Type: "text", Text: "see:"}, {Type: "image", MimeType: "image/png", Data: png4}}}
	want := "see:\n[image/png, 3 B: not sent, this path carries text only]"
	if got := toolResultText(&res); got != want {
		t.Errorf("toolResultText = %q, want %q", got, want)
	}
}

func TestPartNoteSizes(t *testing.T) {
	big := Part{Type: PartImage, Data: strings.Repeat("A", 4*1024*1024/3)}
	if got := PartNote(big, "why"); got != "[image, 1023 KB: not sent, why]" {
		t.Errorf("PartNote = %q", got)
	}
}

func TestMessagePartsRoundTripJSON(t *testing.T) {
	m := Message{Role: RoleTool, ToolCallID: "c1", Text: "x", Parts: []Part{{Type: PartImage, MimeType: "image/png", Data: png4}}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back Message
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, m) {
		t.Errorf("round trip = %+v, want %+v", back, m)
	}
	if raw, _ := json.Marshal(Message{Role: RoleUser, Text: "hi"}); strings.Contains(string(raw), "parts") {
		t.Errorf("a message without parts marshals %s, want no parts key", raw)
	}
}

func TestRunnerSendsToolImagesAsParts(t *testing.T) {
	src := NewFuncSource()
	def := core.ToolDef{Name: "snap", Description: "takes a screenshot", InputSchema: map[string]any{"type": "object"}}
	if err := src.AddToolFunc(def, func(context.Context, map[string]any) (*core.ToolResult, error) {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "the screen"}, {Type: "image", MimeType: "image/png", Data: png4}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "snap", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "I see it."},
	)
	if _, err := newRunner(t, stub, src).Run(context.Background(), []Message{{Role: RoleUser, Text: "look"}}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	tool := stub.Requests()[1].Messages[2]
	want := Message{Role: RoleTool, ToolCallID: "c1", Text: "the screen", Parts: []Part{{Type: PartImage, MimeType: "image/png", Data: png4}}}
	if !reflect.DeepEqual(tool, want) {
		t.Errorf("tool message = %+v, want %+v", tool, want)
	}
}

func TestSplitParts(t *testing.T) {
	img, aud := Part{Type: PartImage}, Part{Type: PartAudio}
	sent, dropped := SplitParts([]Part{img, aud}, []string{PartImage})
	if !reflect.DeepEqual(sent, []Part{img}) || !reflect.DeepEqual(dropped, []Part{aud}) {
		t.Errorf("SplitParts = %v %v", sent, dropped)
	}
}
