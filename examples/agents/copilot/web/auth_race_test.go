package main

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panyam/chakra/server"
)

// The board page sends several calls at once with one login token. Each of
// them has to reach the server as the signed-in user.
func TestConcurrentCallsWithOneTokenAllKeepTheirUser(t *testing.T) {
	var issuer *devIssuer
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer.jwks().ServeHTTP(w, r)
	}))
	defer ts.Close()
	var err error
	if issuer, err = newDevIssuer(ts.URL); err != nil {
		t.Fatal(err)
	}
	identify := server.IdentityFromValidator(issuer.validator("agent"))
	tok, _, err := issuer.mint("alice", "agent", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	const workers, calls = 8, 500
	var lost atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range calls {
				r := httptest.NewRequest(http.MethodPost, "/", nil)
				r.Header.Set("Authorization", "Bearer "+tok)
				if user, err := identify(r); err != nil || user != "alice" {
					lost.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if n := lost.Load(); n > 0 {
		t.Errorf("%d of %d valid calls were not identified as alice", n, workers*calls)
	}
}
