package provider

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
)

type connKey struct{}

// A server that closes a kept-alive connection when a second request comes
// in on it, with no answer. llama-server did this under two concurrent
// exercises, and the request failed with "EOF (reused connection, idle 0s)"
// (#537).
func closesReusedConnections(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	served := map[net.Conn]int{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		c := r.Context().Value(connKey{}).(net.Conn)
		mu.Lock()
		served[c]++
		n := served[c]
		mu.Unlock()
		if n > 1 {
			hc, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				hc.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	srv.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, connKey{}, c) }
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func TestALlamaCppProviderOpensAConnectionPerRequest(t *testing.T) {
	recordWaits(t)
	srv := closesReusedConnections(t)
	p, err := NewLlamaCpp(LlamaCppConfig{BaseURL: srv.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	req := agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}
	for i := 0; i < 3; i++ {
		resp, err := p.Generate(context.Background(), req)
		if err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		if resp.Text != "ok" {
			t.Fatalf("request %d: text %q", i+1, resp.Text)
		}
	}
}
