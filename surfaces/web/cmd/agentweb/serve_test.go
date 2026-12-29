package main

import (
	"context"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"
)

// startServe runs serve on a loopback port with handler and returns its base
// URL, a cancel that triggers shutdown, and a channel carrying serve's result.
func startServe(t *testing.T, handler http.Handler) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, handler) }()
	t.Cleanup(cancel)
	return "http://" + ln.Addr().String(), cancel, done
}

// openRequest starts a GET whose handler blocks, and returns once the handler
// has the request.
func openRequest(t *testing.T, url string, started <-chan struct{}) {
	t.Helper()
	go func() {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never got the request")
	}
}

func TestServe_ShutdownCancelsOpenStreams(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	url, stop, done := startServe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	openRequest(t, url, started)

	t0 := time.Now()
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(drainTimeout + 5*time.Second):
		t.Fatal("serve did not return")
	}
	if took := time.Since(t0); took > time.Second {
		t.Errorf("shutdown took %s with a stream open; the stream's context should end at once", took)
	}
	select {
	case <-cancelled:
	default:
		t.Error("the open request's context was never cancelled")
	}
}

func TestServe_ClosesHandlersThatIgnoreTheirContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	url, stop, done := startServe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	}))
	openRequest(t, url, started)

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v; past the drain it should close connections and return cleanly", err)
		}
	case <-time.After(drainTimeout + 5*time.Second):
		t.Fatal("serve did not return after the drain timeout")
	}
}

func TestIsLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"localhost:8090": true, "127.0.0.1:8090": true, "[::1]:8090": true,
		":8090": false, "0.0.0.0:8090": false, "192.168.1.5:8090": false,
	} {
		if got := isLoopback(addr); got != want {
			t.Errorf("isLoopback(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestServeURLs(t *testing.T) {
	ipnet := func(s string) net.Addr { return &net.IPNet{IP: net.ParseIP(s)} }
	ifaces := []net.Addr{ipnet("127.0.0.1"), ipnet("192.168.1.5"), ipnet("169.254.3.4"), ipnet("fe80::1"), ipnet("fd00::7"), ipnet("100.64.0.9")}
	for addr, want := range map[string][]string{
		":8090":            {"http://localhost:8090/", "http://192.168.1.5:8090/", "http://100.64.0.9:8090/"},
		"0.0.0.0:8090":     {"http://localhost:8090/", "http://192.168.1.5:8090/", "http://100.64.0.9:8090/"},
		"localhost:8090":   {"http://localhost:8090/"},
		"192.168.1.5:8090": {"http://192.168.1.5:8090/"},
		"[::1]:8090":       {"http://[::1]:8090/"},
	} {
		if got := serveURLs(addr, 8090, ifaces); !slices.Equal(got, want) {
			t.Errorf("serveURLs(%q) = %v, want %v", addr, got, want)
		}
	}
	if got := serveURLs("localhost:0", 41234, ifaces); !slices.Equal(got, []string{"http://localhost:41234/"}) {
		t.Errorf("port 0 gave %v, want the port the listener got", got)
	}
}
