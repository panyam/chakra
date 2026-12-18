package connection

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// rotating hands out "t1", then "t2" after each Invalidate.
type rotating struct {
	mu          sync.Mutex
	n           int
	invalidated int
}

func (r *rotating) Token() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return "t" + string(rune('1'+r.n)), nil
}

func (r *rotating) Invalidate() {
	r.mu.Lock()
	r.n++
	r.invalidated++
	r.mu.Unlock()
}

// gateway accepts only the bearer token want, and records each request's
// token and body.
type gateway struct {
	mu     sync.Mutex
	want   string
	tokens []string
	bodies []string
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	g.tokens = append(g.tokens, r.Header.Get("Authorization"))
	g.bodies = append(g.bodies, string(body))
	ok := r.Header.Get("Authorization") == "Bearer "+g.want
	g.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

func post(t *testing.T, c *http.Client, url string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader([]byte(`{"q":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer stale-key")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestBearerClientSendsTheSourcesToken(t *testing.T) {
	g := &gateway{want: "abc"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	if code := post(t, BearerClient(StaticToken("abc"), nil), srv.URL); code != 200 {
		t.Fatalf("status %d, tokens %q", code, g.tokens)
	}
	if g.tokens[0] != "Bearer abc" {
		t.Fatalf("sent %q, want the source's token in place of the request's own", g.tokens[0])
	}
}

// The gateway revoked t1. One 401 invalidates it, and the same request goes
// again, body and all, with t2.
func TestBearerClientRetriesOnceWithAFreshToken(t *testing.T) {
	g := &gateway{want: "t2"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	src := &rotating{}
	if code := post(t, BearerClient(src, nil), srv.URL); code != 200 {
		t.Fatalf("status %d after retry, tokens %q", code, g.tokens)
	}
	if len(g.tokens) != 2 || g.tokens[0] != "Bearer t1" || g.tokens[1] != "Bearer t2" {
		t.Fatalf("tokens %q, want t1 then t2", g.tokens)
	}
	if g.bodies[1] != `{"q":1}` {
		t.Fatalf("the retry sent body %q", g.bodies[1])
	}
}

func TestBearerClientRetriesOnlyOnce(t *testing.T) {
	g := &gateway{want: "never"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	src := &rotating{}
	if code := post(t, BearerClient(src, nil), srv.URL); code != http.StatusUnauthorized {
		t.Fatalf("status %d, want the second 401 passed back", code)
	}
	if len(g.tokens) != 2 || src.invalidated != 1 {
		t.Fatalf("%d requests and %d invalidations, want 2 and 1", len(g.tokens), src.invalidated)
	}
}

// A source that can't invalidate gets no retry, since the same token would
// fail the same way.
func TestBearerClientDoesNotRetryAStaticToken(t *testing.T) {
	g := &gateway{want: "other"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	if code := post(t, BearerClient(StaticToken("abc"), nil), srv.URL); code != http.StatusUnauthorized {
		t.Fatalf("status %d", code)
	}
	if len(g.tokens) != 1 {
		t.Fatalf("%d requests, want 1", len(g.tokens))
	}
}
