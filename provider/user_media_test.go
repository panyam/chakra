package provider

import (
	"testing"

	agent "github.com/panyam/chakra"
)

// A caller puts a picture in a user message, as a program that shows the model
// a screenshot does. Each provider sends it, and says what it can't send.
func TestAUserMessagesMediaIsSent(t *testing.T) {
	const noAudio = `[audio/wav, 3 B: not sent, this connection takes no audio]`
	msgs := func(body map[string]any, key string) map[string]any {
		return body[key].([]map[string]any)[0]
	}
	openai := func(cfg OpenAIConfig) func(agent.ProviderRequest) any {
		return func(r agent.ProviderRequest) any {
			return msgs(openaiFor(t, cfg).buildBody(r, false), "messages")["content"]
		}
	}
	responses := func(r agent.ProviderRequest) any {
		return msgs(newTestResponsesProvider(t, "http://x", ResponsesConfig{}).buildBody(r, r.Messages, "", false), "input")["content"]
	}
	anthropic := func(r agent.ProviderRequest) any {
		return msgs(newTestAnthropic(t, "http://unused").buildBody(r, false), "messages")["content"]
	}
	gemini := func(r agent.ProviderRequest) any {
		return msgs((&Gemini{}).buildBody(r, false), "contents")["parts"]
	}
	both := []agent.Part{pngPart, wavPart}
	for _, tc := range []struct {
		name  string
		send  func(agent.ProviderRequest) any
		text  string
		parts []agent.Part
		want  string
	}{
		{"openai", openai(OpenAIConfig{}), "look", both,
			`[{"text":"look\n` + noAudio + `","type":"text"},{"image_url":{"url":"data:image/png;base64,iVBO"},"type":"image_url"}]`},
		{"openai without images", openai(OpenAIConfig{NoImages: true}), "look", []agent.Part{pngPart},
			`"look\n[image/png, 3 B: not sent, this connection takes no images]"`},
		{"openai, a picture alone", openai(OpenAIConfig{}), "", []agent.Part{pngPart},
			`[{"image_url":{"url":"data:image/png;base64,iVBO"},"type":"image_url"}]`},
		{"openai, text alone", openai(OpenAIConfig{}), "look", nil, `"look"`},
		{"responses", responses, "look", both,
			`[{"text":"look\n` + noAudio + `","type":"input_text"},{"image_url":"data:image/png;base64,iVBO","type":"input_image"}]`},
		{"responses, text alone", responses, "look", nil, `"look"`},
		{"anthropic", anthropic, "look", both,
			`[{"text":"look\n` + noAudio + `","type":"text"},{"source":{"data":"iVBO","media_type":"image/png","type":"base64"},"type":"image"}]`},
		{"anthropic, a picture alone", anthropic, "", []agent.Part{pngPart},
			`[{"source":{"data":"iVBO","media_type":"image/png","type":"base64"},"type":"image"}]`},
		{"anthropic, text alone", anthropic, "look", nil, `[{"text":"look","type":"text"}]`},
		{"gemini", gemini, "look", both,
			`[{"text":"look"},{"inlineData":{"data":"iVBO","mimeType":"image/png"}},{"inlineData":{"data":"UklG","mimeType":"audio/wav"}}]`},
		{"gemini, an image type it can't take", gemini, "", []agent.Part{{Type: agent.PartImage, MimeType: "image/bmp", Data: "Qk0A"}},
			`[{"text":"[image/bmp, 3 B: not sent, this connection takes no images]"}]`},
	} {
		got := jsonOf(t, tc.send(agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: tc.text, Parts: tc.parts}}}))
		if got != tc.want {
			t.Errorf("%s sent\n %s\nwant\n %s", tc.name, got, tc.want)
		}
	}
}
