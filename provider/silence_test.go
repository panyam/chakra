package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
)

// A second is long enough that a busy CI machine doesn't look silent.
const testIdle = time.Second

// pausing writes each piece, waiting gap before every one after the first. It
// then goes silent until the client leaves. With no pieces it never sends
// headers.
func pausing(t *testing.T, gap time.Duration, end bool, pieces ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		for i, p := range pieces {
			if i == 0 {
				w.Header().Set("Content-Type", "text/event-stream")
			} else {
				time.Sleep(gap)
			}
			fmt.Fprint(w, p)
			w.(http.Flusher).Flush()
		}
		if !end {
			<-r.Context().Done()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func chunk(text string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", text)
}

// readAll collects a stream's text and the error that ended it.
func readAll(t *testing.T, p agent.Provider) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*testIdle)
	defer cancel()
	s, err := p.Stream(ctx, agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
	if err != nil {
		return "", err
	}
	defer s.Close()
	var b strings.Builder
	for {
		d, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return b.String(), nil
		}
		if err != nil {
			return b.String(), err
		}
		b.WriteString(d.Text)
	}
}

func TestEveryProviderGivesUpOnASilentReply(t *testing.T) {
	type build func(url string, hc *http.Client) (agent.Provider, error)
	builds := map[string]struct {
		build build
		half  string // part of a reply that says "half"
	}{
		"openai": {func(url string, hc *http.Client) (agent.Provider, error) {
			return NewOpenAI(OpenAIConfig{BaseURL: url, Model: "m", HTTPClient: hc})
		}, chunk("half")},
		"responses": {func(url string, hc *http.Client) (agent.Provider, error) {
			return NewResponses(ResponsesConfig{BaseURL: url, Model: "m", HTTPClient: hc})
		}, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"}\n\n"},
		"anthropic": {func(url string, hc *http.Client) (agent.Provider, error) {
			return NewAnthropic(AnthropicConfig{BaseURL: url, Model: "m", APIKey: "k", HTTPClient: hc})
		}, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"half\"}}\n\n"},
		"gemini": {func(url string, hc *http.Client) (agent.Provider, error) {
			return NewGemini(GeminiConfig{BaseURL: url, Model: "m", APIKey: "k", HTTPClient: hc})
		}, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"half\"}]}}]}\n\n"},
	}
	for name, c := range builds {
		for _, when := range []string{"before any headers", "halfway", "without streaming"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				t.Parallel()
				var pieces []string
				if when == "halfway" {
					pieces = []string{c.half}
				}
				p, err := c.build(pausing(t, 0, false, pieces...).URL, IdleTimeoutClient(nil, testIdle))
				if err != nil {
					t.Fatal(err)
				}
				var text string
				if when == "without streaming" {
					_, err = p.Generate(t.Context(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
				} else {
					text, err = readAll(t, p)
				}
				if !errors.Is(err, agent.ErrReplySilent) || err.Error() != "agent: the model sent nothing for 1s" {
					t.Errorf("err = %v, want the silence and how long it was", err)
				}
				if want := map[bool]string{true: "half"}[when == "halfway"]; text != want {
					t.Errorf("text = %q, want %q", text, want)
				}
				if err != nil && !TransportErrorText("turn failed: "+err.Error()) {
					t.Error("TransportErrorText misses it, so an eval would blame the model")
				}
			})
		}
	}
}

func TestASlowReplyIsNotSilent(t *testing.T) {
	gap := testIdle / 2
	for name, pieces := range map[string][]string{
		"chunks":     {chunk("a"), chunk("b"), chunk("c"), chunk("d"), "data: [DONE]\n\n"},
		"keep-alive": {": keep-alive\n\n", ": keep-alive\n\n", ": keep-alive\n\n", ": keep-alive\n\n", chunk("abcd") + "data: [DONE]\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, err := NewOpenAI(OpenAIConfig{BaseURL: pausing(t, gap, true, pieces...).URL, Model: "m", HTTPClient: IdleTimeoutClient(nil, testIdle)})
			if err != nil {
				t.Fatal(err)
			}
			if text, err := readAll(t, p); err != nil || text != "abcd" {
				t.Errorf("got %q, %v, want the whole reply", text, err)
			}
		})
	}
}

func TestTimeBetweenReadsIsNotSilence(t *testing.T) {
	t.Parallel()
	srv := pausing(t, 0, true, "one", strings.Repeat("x", 1<<20))
	resp, err := IdleTimeoutClient(nil, testIdle/4).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(testIdle)
	if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != 1<<20 {
		t.Errorf("read %d bytes, %v, after a pause of the caller's own", n, err)
	}
}

func TestCancellingASilentCallIsNotSilence(t *testing.T) {
	t.Parallel()
	p, err := NewOpenAI(OpenAIConfig{BaseURL: pausing(t, 0, false).URL, Model: "m", HTTPClient: IdleTimeoutClient(nil, time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err = p.Stream(ctx, agent.ProviderRequest{})
	if !errors.Is(err, context.Canceled) || errors.Is(err, agent.ErrReplySilent) {
		t.Errorf("err = %v, want the cancel", err)
	}
}

func TestDefaultIdleTimeouts(t *testing.T) {
	limit := func(hc *http.Client) time.Duration {
		if it, ok := hc.Transport.(*idleTransport); ok {
			return it.limit
		}
		return 0
	}
	openai, _ := NewOpenAI(OpenAIConfig{BaseURL: "http://x", Model: "m"})
	responses, _ := NewResponses(ResponsesConfig{BaseURL: "http://x", Model: "m"})
	anthropic, _ := NewAnthropic(AnthropicConfig{BaseURL: "http://x", Model: "m", APIKey: "k"})
	gemini, _ := NewGemini(GeminiConfig{BaseURL: "http://x", Model: "m", APIKey: "k"})
	embedder, _ := NewOpenAIEmbedder(OpenAIEmbedderConfig{BaseURL: "http://x", Model: "m"})
	llama, _ := NewLlamaCpp(LlamaCppConfig{})
	vllm, _ := NewVLLM(VLLMConfig{Model: "m"})
	ollama, _ := NewOllama(OllamaConfig{Model: "m"})
	slowLlama, _ := NewLlamaCpp(LlamaCppConfig{IdleTimeout: time.Hour})
	own, _ := NewOpenAI(OpenAIConfig{BaseURL: "http://x", Model: "m", HTTPClient: &http.Client{}})
	for name, c := range map[string]struct {
		hc   *http.Client
		want time.Duration
	}{
		"openai":              {openai.http, DefaultIdleTimeout},
		"responses":           {responses.http, DefaultIdleTimeout},
		"anthropic":           {anthropic.http, DefaultIdleTimeout},
		"gemini":              {gemini.http, DefaultIdleTimeout},
		"embedder":            {embedder.http, DefaultIdleTimeout},
		"llama.cpp":           {llama.http, 0},
		"vllm":                {vllm.http, 0},
		"ollama":              {ollama.http, 0},
		"llama.cpp, an hour":  {slowLlama.http, time.Hour},
		"the caller's client": {own.http, 0},
		"negative":            {IdleTimeoutClient(nil, -1), 0},
	} {
		if got := limit(c.hc); got != c.want {
			t.Errorf("%s waits %s, want %s", name, got, c.want)
		}
	}
	if tr := slowLlama.http.Transport.(*idleTransport).next.(*http.Transport); !tr.DisableKeepAlives {
		t.Error("a limit turned connection reuse back on for llama.cpp (#537)")
	}
}
