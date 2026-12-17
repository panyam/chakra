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
// NewSource refuses a NetworkConfig for the same reason.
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
