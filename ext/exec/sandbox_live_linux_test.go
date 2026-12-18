//go:build exec_live && linux

package exec

import (
	"net"
	"strings"
	"testing"
)

// Under bwrap a command has a network namespace of its own. A server the test
// process starts on the host's loopback is out of its reach, unlike on macOS.
// A dev server started by one command can't be reached by the next either.
// A NetworkConfig reaches its proxy through the bridge for the same reason.
func TestLiveHostLoopbackIsOutOfReach(t *testing.T) {
	root := workspace(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	src := liveSource(t, root, CommandSpec{
		Name: "dial", Argv: helperArgv(t, "dial", ln.Addr().String()), Description: "Dial loopback.",
	})
	if got := call(t, src, "run_dial", nil); strings.Contains(got, "connected") {
		t.Fatalf("a command under bwrap reached the host's loopback: %q", got)
	}
}

// TestLiveBridgedCommandGoesThroughTheAllowlist runs #533 under real bwrap.
// The command has its own network namespace, so it reaches the proxy only
// through the bridge. Through it, the command reaches an allowed host, and the
// proxy refuses another host.
func TestLiveBridgedCommandGoesThroughTheAllowlist(t *testing.T) {
	ok := okServer(t, "reached the allowed host")
	fakeHosts(t, map[string]string{"allowed.test": ok.Listener.Addr().String(), "blocked.test": ok.Listener.Addr().String()})
	src, err := NewSource(Config{
		Roots: []string{workspace(t)},
		Commands: []CommandSpec{
			{Name: "get_allowed", Argv: helperArgv(t, "proxyget", "http://allowed.test/"), Description: "Fetch.", ReadOnly: true},
			{Name: "get_blocked", Argv: helperArgv(t, "proxyget", "http://blocked.test/"), Description: "Fetch.", ReadOnly: true},
		},
		Network: &NetworkConfig{Allow: []string{"allowed.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if src.sandbox.Name() != "bwrap" {
		t.Fatalf("expected bwrap, got %s", src.sandbox.Name())
	}
	if got := call(t, src, "run_get_allowed", nil); !strings.Contains(got, "200 reached the allowed host") {
		t.Errorf("allowed host: %q", got)
	}
	if got := call(t, src, "run_get_blocked", nil); !strings.Contains(got, "403") || strings.Contains(got, "reached the allowed host") {
		t.Errorf("blocked host: %q", got)
	}
}
