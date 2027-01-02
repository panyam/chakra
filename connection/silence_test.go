package connection

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

func TestIdleTimeoutSec(t *testing.T) {
	for _, c := range []struct {
		json string
		want time.Duration
	}{
		{`{"type": "openai"}`, provider.DefaultIdleTimeout},
		{`{"baseUrl": "https://api.deepseek.com"}`, provider.DefaultIdleTimeout},
		{`{"type": "litellm"}`, provider.DefaultIdleTimeout},
		{`{"type": "openai", "idleTimeoutSec": 30}`, 30 * time.Second},
		{`{"type": "llamacpp", "idleTimeoutSec": 1800}`, 30 * time.Minute},
	} {
		var conn Config
		if err := json.Unmarshal([]byte(c.json), &conn); err != nil {
			t.Fatal(err)
		}
		if got := conn.IdleTimeout(); got != c.want {
			t.Errorf("%s waits %s, want %s", c.json, got, c.want)
		}
	}
	for _, c := range []Config{{Type: "lmstudio"}, {Type: "llamacpp"}, {Type: "vllm"}, {Type: "ollama"}, {Type: "openai", IdleTimeoutSec: -1}} {
		if got := c.IdleTimeout(); got >= 0 {
			t.Errorf("%+v waits %s, want no limit", c, got)
		}
	}
}

// Each Type builds its client in its own branch of Build, so each can forget
// the limit.
func TestEveryTypeHonorsIdleTimeoutSec(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // so the server sees the client leave
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	conns := []Config{}
	for typ := range baseURLs {
		conns = append(conns, Config{Type: typ})
	}
	for _, api := range []string{"openai", "openai-responses", "anthropic", "gemini"} {
		conns = append(conns, Config{Type: TypeDatabricks, API: api})
	}
	for _, c := range conns {
		t.Run(fmt.Sprint(c.Type, c.API), func(t *testing.T) {
			t.Parallel()
			c.BaseURL, c.Model, c.APIKey, c.IdleTimeoutSec = srv.URL, "m", "k", 1
			p, err := Build(c)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Generate(t.Context(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); !errors.Is(err, agent.ErrReplySilent) {
				t.Errorf("err = %v, want ErrReplySilent", err)
			}
		})
	}
}
