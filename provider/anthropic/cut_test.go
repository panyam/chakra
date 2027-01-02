package anthropic

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	agent "github.com/panyam/chakra"
)

func TestACutReply(t *testing.T) {
	half := okStream[:strings.Index(okStream, "event: content_block_stop")]
	failed := half + "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"
	for name, c := range map[string]struct {
		body   string
		status int
		hangUp bool
		cut    bool
	}{
		"the connection breaks":                  {half, 200, true, true},
		"the connection breaks before any event": {": hi\n\n", 200, true, true},
		"it ends without a finish":               {half, 200, false, true},
		"the server sends an error":              {failed, 200, false, false},
		"a refusal breaks":                       {`{"type":"err`, 400, true, false}, // the SDK sends this again itself
		"a whole reply":                          {okStream, 200, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
				w.(http.Flusher).Flush()
				if c.hangUp {
					conn, _, _ := w.(http.Hijacker).Hijack()
					conn.Close()
				}
			}))
			t.Cleanup(srv.Close)
			cl := sdk.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("k")) // with the SDK's own retries
			p, err := New(&cl, Config{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			s, err := p.Stream(t.Context(), conversation())
			for err == nil {
				_, err = s.Recv()
			}
			whole := c.body == okStream
			if errors.Is(err, agent.ErrReplyCut) != c.cut || (err == io.EOF) != whole {
				t.Errorf("Stream: %v", err)
			}
			_, err = p.Generate(t.Context(), conversation())
			if errors.Is(err, agent.ErrReplyCut) != c.cut || (err == nil) != whole {
				t.Errorf("Generate: %v", err)
			}
			if n := calls.Load(); n != 2 && c.status == http.StatusOK {
				t.Errorf("%d requests for two calls, so the SDK sent one again", n)
			}
		})
	}
}
