package connection

import (
	"fmt"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

// TypeDatabricks is the connection type for Databricks Unity AI Gateway
// (#546). The gateway serves models of several families from one workspace,
// under /ai-gateway on the workspace host, and Config.API picks the wire:
//
//	"openai"            <workspace>/ai-gateway/mlflow/v1/chat/completions
//	"openai-responses"  <workspace>/ai-gateway/openai/v1/responses
//	"anthropic"         <workspace>/ai-gateway/anthropic/v1/messages
//	"gemini"            <workspace>/ai-gateway/gemini/v1beta/models/<model>:generateContent
//
// "openai-responses" keeps a GPT reasoning model's reasoning across tool
// steps (#598). The gateway stores no responses, so the provider resends the
// history on each call, with the reasoning encrypted
// (provider.ResponsesConfig.NoStore). As on the "openai-responses" and
// "anthropic" types, the model takes no temperature on those wires unless
// Config.Temperature says it does. On the
// "openai" wire it takes one unless Config.Temperature is false.
//
// BaseURL is the workspace URL, and Model is the gateway's model name, such
// as "system.ai.claude-sonnet-4-5". The credential goes as a bearer token on
// every wire: Tokens when set, such as an Entra ID token, else the key from
// APIKey or APIKeyEnv, such as a personal access token.
const TypeDatabricks = "databricks-unity-ai-gateway"

// databricksAPIs maps Config.API to its path under the workspace URL.
var databricksAPIs = map[string]string{
	"openai":           "/ai-gateway/mlflow/v1",
	"openai-responses": "/ai-gateway/openai/v1",
	"anthropic":        "/ai-gateway/anthropic",
	"gemini":           "/ai-gateway/gemini/v1beta",
}

func databricks(c Config, workspace, key string) (agent.Provider, error) {
	path, ok := databricksAPIs[c.API]
	if !ok {
		return nil, fmt.Errorf("connection: %s needs api set to openai, openai-responses, anthropic or gemini, not %q", TypeDatabricks, c.API)
	}
	tokens := c.Tokens
	if tokens == nil {
		if key == "" {
			return nil, fmt.Errorf("connection: %s needs a token: an entra block, apiKeyEnv, or Tokens", TypeDatabricks)
		}
		tokens = StaticToken(key)
	}
	hc := BearerClient(tokens, provider.IdleTimeoutClient(nil, c.IdleTimeout()))
	base := strings.TrimSuffix(workspace, "/") + path
	switch c.API {
	case "anthropic":
		return provider.NewAnthropic(provider.AnthropicConfig{BaseURL: base, Model: c.Model, MaxTokens: c.MaxTokens, Temperature: c.Temperature != nil && *c.Temperature, HTTPClient: hc})
	case "openai-responses":
		return provider.NewResponses(provider.ResponsesConfig{
			BaseURL:         base,
			Model:           c.Model,
			HTTPClient:      hc,
			ReasoningEffort: c.ReasoningEffort,
			Temperature:     c.Temperature != nil && *c.Temperature,
			NoStore:         true,
		})
	case "gemini":
		return provider.NewGemini(provider.GeminiConfig{BaseURL: base, Model: c.Model, MaxTokens: c.MaxTokens, HTTPClient: hc})
	default:
		return provider.NewOpenAI(provider.OpenAIConfig{BaseURL: base, Model: c.Model, NoImages: noImages(c), NoTemperature: c.Temperature != nil && !*c.Temperature, HTTPClient: hc})
	}
}
