//go:build unix

package exec

import (
	"context"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestATimeoutKillsTheWholeProcessTree checks why the command runs in its own
// process group.
//
// A command is normally a launcher, and its children do the work. Killing only
// the launcher leaves those children holding the workspace and the pipes. The
// helper starts a grandchild that sleeps far past the timeout and prints its
// pid. Afterwards the test checks whether that pid is still there.
//
// The timeout covers the helper's start too. On a busy machine it can end
// before the helper prints the pid, so the test tries again with a longer one.
func TestATimeoutKillsTheWholeProcessTree(t *testing.T) {
	var pid int
	for timeout := 500 * time.Millisecond; pid == 0; timeout *= 4 {
		src := mustSource(t, baseConfig(t, CommandSpec{
			Name:        "launcher",
			Argv:        helperArgv(t, "spawn"),
			Description: "Start a child and wait.",
			Timeout:     timeout,
		}))
		res, err := src.Call(context.Background(), "run_launcher", nil)
		if err != nil {
			t.Fatal(err)
		}
		out := res.Content[0].Text
		if pid = printedPID(out); pid == 0 && timeout > 30*time.Second {
			t.Fatalf("the helper did not report a grandchild pid in %s:\n%s", timeout, out)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return // gone
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("grandchild %d outlived the timeout; the kill reached only the process we started", pid)
}

func grandchildPID(t *testing.T, out string) int {
	t.Helper()
	pid := printedPID(out)
	if pid == 0 {
		t.Fatalf("the helper did not report a grandchild pid:\n%s", out)
	}
	return pid
}

// printedPID is the pid the helper printed, or 0 when it printed none.
func printedPID(out string) int {
	for _, line := range strings.Split(out, "\n") {
		if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && pid > 1 {
			return pid
		}
	}
	return 0
}
