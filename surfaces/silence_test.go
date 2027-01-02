package surfaces

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// Anthropic's SDK resends a request that got no response. With a limit of ten
// minutes, that would keep a silent call waiting for half an hour.
func TestASilentAnthropicCallIsSentOnce(t *testing.T) {
	for name, half := range map[string]string{
		"before any headers": "",
		"halfway":            "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				io.Copy(io.Discard, r.Body)
				if half != "" {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, half)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			t.Cleanup(srv.Close)
			p, err := ConnectionTypes().Build(host.ConnectionConfig{Type: "anthropic", BaseURL: srv.URL, Model: "m", APIKey: "k", IdleTimeoutSec: 1})
			if err != nil {
				t.Fatal(err)
			}
			req := agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}
			s, err := p.Stream(t.Context(), req)
			for err == nil {
				_, err = s.Recv()
			}
			if !errors.Is(err, agent.ErrReplySilent) {
				t.Errorf("Stream: %v, want ErrReplySilent", err)
			}
			if _, err := p.Generate(t.Context(), req); !errors.Is(err, agent.ErrReplySilent) {
				t.Errorf("Generate: %v, want ErrReplySilent", err)
			}
			if n := calls.Load(); n != 2 {
				t.Errorf("the server got %d requests for two calls", n)
			}
		})
	}
}
