package connection

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
)

// fakeDatabricks answers each wire's route under /ai-gateway with "hi", and
// only for the bearer token want. A request that also carries a provider's own
// key header fails, since the gateway takes the bearer token alone.
type fakeDatabricks struct {
	mu     sync.Mutex
	want   string
	paths  []string
	bodies []map[string]any
}

func (f *fakeDatabricks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.bodies = append(f.bodies, body)
	want := f.want
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+want || r.Header.Get("x-api-key") != "" || r.Header.Get("x-goog-api-key") != "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/ai-gateway/mlflow/v1/chat/completions":
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	case r.URL.Path == "/ai-gateway/openai/v1/responses":
		_, _ = w.Write([]byte(`{"id":"resp_1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}`))
	case r.URL.Path == "/ai-gateway/anthropic/v1/messages":
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	case strings.HasPrefix(r.URL.Path, "/ai-gateway/gemini/v1beta/models/system.ai.m:generateContent"):
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func askHi(t *testing.T, c Config) string {
	t.Helper()
	p, err := Build(c)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Text
}

func TestDatabricksRunsEachAPIWithTheBearerToken(t *testing.T) {
	for _, api := range []string{"openai", "openai-responses", "anthropic", "gemini"} {
		t.Run(api, func(t *testing.T) {
			f := &fakeDatabricks{want: "pat-1"}
			srv := httptest.NewServer(f)
			defer srv.Close()
			t.Setenv("DATABRICKS_TOKEN_TEST", "pat-1")
			got := askHi(t, Config{Type: TypeDatabricks, API: api, BaseURL: srv.URL + "/", Model: "system.ai.m", APIKeyEnv: "DATABRICKS_TOKEN_TEST"})
			if got != "hi" {
				t.Fatalf("answer %q from %q", got, f.paths)
			}
		})
	}
}

// The first token has expired at the gateway. The connection gets a fresh
// one from its source, and the call still succeeds.
func TestDatabricksRefreshesAnExpiredToken(t *testing.T) {
	f := &fakeDatabricks{want: "t2"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	src := &rotating{}
	if got := askHi(t, Config{Type: TypeDatabricks, API: "anthropic", BaseURL: srv.URL, Model: "system.ai.m", Tokens: src}); got != "hi" {
		t.Fatalf("answer %q", got)
	}
	if src.invalidated != 1 {
		t.Fatalf("%d invalidations, want 1", src.invalidated)
	}
}

func TestDatabricksConfigErrors(t *testing.T) {
	cases := map[string]Config{
		"no api":       {Type: TypeDatabricks, BaseURL: "https://w", Model: "m", Tokens: StaticToken("x")},
		"unknown api":  {Type: TypeDatabricks, API: "cohere", BaseURL: "https://w", Model: "m", Tokens: StaticToken("x")},
		"no token":     {Type: TypeDatabricks, API: "openai", BaseURL: "https://w", Model: "m"},
		"no workspace": {Type: TypeDatabricks, API: "openai", Model: "m", Tokens: StaticToken("x")},
	}
	for name, c := range cases {
		if _, err := Build(c); err == nil || !strings.Contains(err.Error(), TypeDatabricks) {
			t.Errorf("%s: err = %v, want one naming %s", name, err, TypeDatabricks)
		}
	}
}

// An app that sets Tokens and also has a key in the environment gets Tokens,
// since a static key can't follow an expiring credential.
func TestDatabricksTokensWinOverAKey(t *testing.T) {
	f := &fakeDatabricks{want: "fresh"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	got := askHi(t, Config{Type: TypeDatabricks, API: "openai", BaseURL: srv.URL, Model: "system.ai.m", APIKey: "stale", Tokens: StaticToken("fresh")})
	if got != "hi" {
		t.Fatalf("answer %q", got)
	}
}

func TestTokensAndEntraOnlyOnTheGateway(t *testing.T) {
	for name, c := range map[string]Config{
		"tokens": {Type: "openai", Model: "m", Tokens: StaticToken("x")},
		"entra":  {Type: "anthropic", Model: "m", Entra: &EntraConfig{Kind: "client-secret"}},
	} {
		if _, err := Build(c); err == nil || !strings.Contains(err.Error(), "only "+TypeDatabricks) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
	_, err := Build(Config{Type: TypeDatabricks, API: "openai", BaseURL: "https://w", Model: "m", Entra: &EntraConfig{Kind: "client-secret"}})
	if err == nil || !strings.Contains(err.Error(), "the host builds") {
		t.Errorf("entra with no Tokens: err = %v", err)
	}
}

// Databricks stores no responses (#598). The Responses wire resends the
// history each call and asks for encrypted reasoning. The gateway's GPT
// models are reasoning models, so a temperature stays out unless the
// connection says the model takes one.
func TestDatabricksResponsesStoresNothingAndSendsNoTemperature(t *testing.T) {
	f := &fakeDatabricks{want: "pat-1"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	p, err := Build(Config{Type: TypeDatabricks, API: "openai-responses", BaseURL: srv.URL, Model: "system.ai.gpt-5-5", APIKey: "pat-1"})
	if err != nil {
		t.Fatal(err)
	}
	if agent.CapabilitiesOf(p).Temperature {
		t.Error("Capabilities.Temperature = true, want false")
	}
	temp := 0.2
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}, Temperature: &temp}); err != nil {
		t.Fatal(err)
	}
	body := f.bodies[0]
	if body["store"] != false || body["include"] == nil {
		t.Errorf("store = %v, include = %v", body["store"], body["include"])
	}
	if _, ok := body["temperature"]; ok {
		t.Errorf("sent temperature %v", body["temperature"])
	}
}

// The chat-completions wire reads the connection's temperature too.
func TestDatabricksOpenAIHonorsTemperatureFalse(t *testing.T) {
	f := &fakeDatabricks{want: "pat-1"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	off := false
	p, err := Build(Config{Type: TypeDatabricks, API: "openai", BaseURL: srv.URL, Model: "system.ai.gpt-5-5", APIKey: "pat-1", Temperature: &off})
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.2
	if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}, Temperature: &temp}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.bodies[0]["temperature"]; ok || agent.CapabilitiesOf(p).Temperature {
		t.Errorf("sent temperature %v, capability %v", f.bodies[0]["temperature"], agent.CapabilitiesOf(p).Temperature)
	}
}

// Both connection types that reach Claude read the connection's temperature.
// Claude 4.7 and later refuse one, so it stays out until the connection asks.
func TestAnthropicSendsATemperatureOnlyWhenTheConnectionSaysSo(t *testing.T) {
	on, off, temp := true, false, 0.2
	for _, typ := range []string{"anthropic", TypeDatabricks} {
		for _, c := range []struct {
			name string
			set  *bool
			want bool
		}{{"absent", nil, false}, {"true", &on, true}, {"false", &off, false}} {
			t.Run(typ+"/"+c.name, func(t *testing.T) {
				var body map[string]any
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_ = json.NewDecoder(r.Body).Decode(&body)
					_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn"}`))
				}))
				defer srv.Close()
				p, err := Build(Config{Type: typ, API: "anthropic", BaseURL: srv.URL, Model: "m", APIKey: "k", Temperature: c.set})
				if err != nil {
					t.Fatal(err)
				}
				if got := agent.CapabilitiesOf(p).Temperature; got != c.want {
					t.Errorf("Capabilities.Temperature = %v, want %v", got, c.want)
				}
				if _, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}, Temperature: &temp}); err != nil {
					t.Fatal(err)
				}
				if _, sent := body["temperature"]; sent != c.want {
					t.Errorf("temperature sent = %v, want %v", sent, c.want)
				}
			})
		}
	}
}
