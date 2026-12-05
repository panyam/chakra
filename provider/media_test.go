package provider

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

var (
	pngPart = agent.Part{Type: agent.PartImage, MimeType: "image/png", Data: "iVBO"}
	wavPart = agent.Part{Type: agent.PartAudio, MimeType: "audio/wav", Data: "UklG"}
	oggPart = agent.Part{Type: agent.PartAudio, MimeType: "audio/ogg", Data: "T2dn"}
)

// mediaStep is one step that called two tools, both with media, and the
// user's next line.
func mediaStep(first, second []agent.Part) agent.ProviderRequest {
	call := func(id string) agent.ToolCall {
		return agent.ToolCall{ID: id, Name: "snap", Args: core.NewRawJSON(json.RawMessage(`{}`))}
	}
	return agent.ProviderRequest{Messages: []agent.Message{
		{Role: agent.RoleUser, Text: "look"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("c1"), call("c2")}},
		{Role: agent.RoleTool, ToolCallID: "c1", Text: "first", Parts: first},
		{Role: agent.RoleTool, ToolCallID: "c2", Parts: second},
		{Role: agent.RoleUser, Text: "and?"},
	}}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Chat completions takes images only in user messages. So both tool
// messages say what follows, and one user message after the step carries
// the media, before the user's next line.
func TestOpenAISendsToolMediaInAUserMessageAfterTheStep(t *testing.T) {
	p := openaiFor(t, OpenAIConfig{Audio: true})
	msgs := p.buildBody(mediaStep([]agent.Part{pngPart}, []agent.Part{wavPart, oggPart}), false)["messages"].([]map[string]any)
	var roles []string
	for _, m := range msgs {
		roles = append(roles, m["role"].(string))
	}
	if want := []string{"user", "assistant", "tool", "tool", "user", "user"}; !slices.Equal(roles, want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	if got := msgs[2]["content"]; got != "first\n[1 attachment(s) follow in the next user message]" {
		t.Errorf("first tool content = %q", got)
	}
	if got := msgs[3]["content"]; got != "[audio/ogg, 3 B: not sent, this connection takes no audio]\n[1 attachment(s) follow in the next user message]" {
		t.Errorf("second tool content = %q", got)
	}
	want := `[{"text":"Attachments from tool call c1:","type":"text"},` +
		`{"image_url":{"url":"data:image/png;base64,iVBO"},"type":"image_url"},` +
		`{"text":"Attachments from tool call c2:","type":"text"},` +
		`{"input_audio":{"data":"UklG","format":"wav"},"type":"input_audio"}]`
	if got := jsonOf(t, msgs[4]["content"]); got != want {
		t.Errorf("media message =\n %s\nwant\n %s", got, want)
	}
	if msgs[5]["content"] != "and?" {
		t.Errorf("the user's next line moved: %v", msgs[5])
	}
}

func TestOpenAIMediaAtTheEndOfTheHistory(t *testing.T) {
	req := mediaStep([]agent.Part{pngPart}, nil)
	req.Messages = req.Messages[:4]
	msgs := openaiFor(t, OpenAIConfig{}).buildBody(req, false)["messages"].([]map[string]any)
	if last := msgs[len(msgs)-1]; last["role"] != "user" || len(msgs) != 5 {
		t.Errorf("messages = %v, want the media message last", msgs)
	}
}

func TestOpenAINoImagesNotesThem(t *testing.T) {
	p := openaiFor(t, OpenAIConfig{NoImages: true})
	msgs := p.buildBody(mediaStep([]agent.Part{pngPart}, []agent.Part{wavPart}), false)["messages"].([]map[string]any)
	if len(msgs) != 5 {
		t.Fatalf("messages = %v, want no media message", msgs)
	}
	if got := msgs[2]["content"]; got != "first\n[image/png, 3 B: not sent, this connection takes no images]" {
		t.Errorf("first tool content = %q", got)
	}
	if got := msgs[3]["content"]; got != "[audio/wav, 3 B: not sent, this connection takes no audio]" {
		t.Errorf("second tool content = %q, audio is off by default", got)
	}
	if c := p.ProviderCapabilities(); len(c.Media) != 0 {
		t.Errorf("Media = %v, want none", c.Media)
	}
}

func TestResponsesSendsToolImagesInTheOutput(t *testing.T) {
	p := newTestResponsesProvider(t, "http://x", ResponsesConfig{})
	req := mediaStep([]agent.Part{pngPart}, []agent.Part{wavPart})
	items := p.buildBody(req, req.Messages, "", false)["input"].([]map[string]any)
	var outputs []any
	for _, it := range items {
		if it["type"] == "function_call_output" {
			outputs = append(outputs, it["output"])
		}
	}
	want := `[[{"text":"first","type":"input_text"},{"image_url":"data:image/png;base64,iVBO","type":"input_image"}],` +
		`"[audio/wav, 3 B: not sent, this connection takes no audio]"]`
	if got := jsonOf(t, outputs); got != want {
		t.Errorf("outputs =\n %s\nwant\n %s", got, want)
	}
}

func TestAnthropicSendsToolImagesAsBlocks(t *testing.T) {
	p := newTestAnthropic(t, "http://unused")
	msgs := p.buildBody(mediaStep([]agent.Part{pngPart}, nil), false)["messages"].([]map[string]any)
	got := jsonOf(t, msgs[2]["content"])
	want := `[{"content":[{"text":"first","type":"text"},{"source":{"data":"iVBO","media_type":"image/png","type":"base64"},"type":"image"}],"tool_use_id":"c1","type":"tool_result"}]`
	if got != want {
		t.Errorf("tool_result =\n %s\nwant\n %s", got, want)
	}
}

func TestMediaCapabilities(t *testing.T) {
	cases := []struct {
		name string
		p    agent.Provider
		want []string
	}{
		{"openai", openaiFor(t, OpenAIConfig{}), []string{agent.PartImage}},
		{"openai with audio", openaiFor(t, OpenAIConfig{Audio: true}), []string{agent.PartImage, agent.PartAudio}},
		{"anthropic", newTestAnthropic(t, "http://unused"), []string{agent.PartImage}},
		{"responses", newTestResponsesProvider(t, "http://x", ResponsesConfig{}), []string{agent.PartImage}},
	}
	for _, c := range cases {
		if got := agent.CapabilitiesOf(c.p).Media; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Media = %v, want %v", c.name, got, c.want)
		}
	}
	both := intersectCapabilities(agent.Capabilities{Media: []string{agent.PartImage, agent.PartAudio}}, agent.Capabilities{Media: []string{agent.PartImage}})
	if !reflect.DeepEqual(both.Media, []string{agent.PartImage}) {
		t.Errorf("failover Media = %v, want image only", both.Media)
	}
}
