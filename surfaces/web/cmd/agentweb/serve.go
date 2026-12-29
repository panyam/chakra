package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"time"

	skhttp "github.com/panyam/servicekit/http"
	"github.com/panyam/servicekit/middleware"
)

// drainTimeout bounds how long shutdown waits for handlers once their contexts
// are cancelled. A Watch or Submit returns as soon as its context ends, so this
// only matters for a handler that ignores its context. After the timeout,
// the remaining connections are closed outright.
const drainTimeout = 3 * time.Second

// serve runs handler on ln until ctx ends or the process gets SIGINT/SIGTERM.
// servicekit's graceful shutdown cancels every request context before it
// drains. So an open Watch returns at once instead of holding up the drain,
// and so does a running Submit. Every browser tab has an open Watch.
func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := &http.Server{Handler: handler}
	middleware.ApplyDefaults(srv)
	// Watch streams for as long as a tab is open and Submit lasts a whole turn,
	// so a write deadline would cut both off mid-response.
	srv.WriteTimeout = 0

	err := skhttp.ListenAndServeGraceful(srv,
		skhttp.WithListener(ln),
		skhttp.WithContext(ctx),
		skhttp.WithDrainTimeout(drainTimeout),
	)
	if errors.Is(err, skhttp.ErrDrainTimeout) {
		// servicekit has already closed what was left; a slow handler is not a
		// reason to exit non-zero.
		log.Printf("agentweb: handlers still running after %s, their connections were closed", drainTimeout)
		return nil
	}
	return err
}
