//go:build exec_live && darwin

package exec

import (
	"net"
	osexec "os/exec"
	"strings"
	"testing"
)

// sandbox-exec lets a command reach the host's loopback. These two tests
// depend on that, so they run on macOS only. On Linux, bwrap gives a command a
// network namespace of its own; sandbox_live_linux_test.go pins that instead.

func TestLiveLoopbackStaysOpen(t *testing.T) {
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
	if got := call(t, src, "run_dial", nil); !strings.Contains(got, "connected") {
		t.Fatalf("a test suite that starts a server on 127.0.0.1 is the ordinary case and must work: %q", got)
	}
}

// TestLiveSandboxedCurlGoesThroughTheAllowlist runs #158 under the real
// backend. A sandboxed curl can only reach loopback. Through the proxy it
// reaches an allowed host, and the proxy refuses another host.
func TestLiveSandboxedCurlGoesThroughTheAllowlist(t *testing.T) {
	curl, err := osexec.LookPath("curl")
	if err != nil {
		t.Skip("no curl")
	}
	ok := okServer(t, "reached the allowed host")
	fakeHosts(t, map[string]string{"allowed.test": ok.Listener.Addr().String(), "blocked.test": ok.Listener.Addr().String()})
	root := t.TempDir()
	src, err := NewSource(Config{
		Roots: []string{root},
		Commands: []CommandSpec{
			{Name: "get_allowed", Argv: []string{curl, "-s", "http://allowed.test/"}, Description: "Fetch.", ReadOnly: true},
			{Name: "get_blocked", Argv: []string{curl, "-s", "http://blocked.test/"}, Description: "Fetch.", ReadOnly: true},
		},
		Network: &NetworkConfig{Allow: []string{"allowed.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if src.sandbox.Name() == "unconfined" {
		t.Fatal("expected the platform sandbox")
	}
	if got := call(t, src, "run_get_allowed", nil); !strings.Contains(got, "reached the allowed host") {
		t.Errorf("allowed host: %q", got)
	}
	if got := call(t, src, "run_get_blocked", nil); !strings.Contains(got, "allowlist") || strings.Contains(got, "reached the allowed host") {
		t.Errorf("blocked host: %q", got)
	}
}
