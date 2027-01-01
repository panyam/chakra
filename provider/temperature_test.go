package provider

import (
	"testing"

	agent "github.com/panyam/chakra"
)

// A provider leaves out a temperature its Capabilities say the model refuses.
// An MCP server's sampling request may carry one, and a reasoning model
// would answer it with a 400.
func TestProvidersSendNoTemperatureTheModelRefuses(t *testing.T) {
	temp := 0.2
	req := agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}, Temperature: &temp}
	newOpenAI := func(cfg OpenAIConfig) map[string]any {
		cfg.BaseURL, cfg.Model = "http://unused", "m"
		p, err := NewOpenAI(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return p.buildBody(req, true)
	}
	newResponses := func(cfg ResponsesConfig) map[string]any {
		return newTestResponsesProvider(t, "http://unused", cfg).buildBody(req, req.Messages, "", true)
	}
	newAnthropic := func(cfg AnthropicConfig) map[string]any {
		cfg.Model = "m"
		p, err := NewAnthropic(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return p.buildBody(req, true)
	}
	cases := []struct {
		name string
		body map[string]any
		want bool
	}{
		{"openai", newOpenAI(OpenAIConfig{}), true},
		{"openai with NoTemperature", newOpenAI(OpenAIConfig{NoTemperature: true}), false},
		{"responses", newResponses(ResponsesConfig{}), false},
		{"responses with Temperature", newResponses(ResponsesConfig{Temperature: true}), true},
		{"anthropic", newAnthropic(AnthropicConfig{}), false},
		{"anthropic with Temperature", newAnthropic(AnthropicConfig{Temperature: true}), true},
	}
	for _, c := range cases {
		if _, sent := c.body["temperature"]; sent != c.want {
			t.Errorf("%s: temperature sent = %v, want %v", c.name, sent, c.want)
		}
	}
}
