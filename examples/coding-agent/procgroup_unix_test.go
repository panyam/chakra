//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A command that times out takes the processes it started with it, so a
// hung check can't leave a server running (#686).
func TestRunLoggedKillsWhatTheCommandStarted(t *testing.T) {
	dir := t.TempDir()
	log, pidFile := filepath.Join(dir, "log"), filepath.Join(dir, "pid")
	start := time.Now()
	err := runLogged(context.Background(), 500*time.Millisecond, dir, nil, log, log, "sh", "-c", "sleep 60 & echo $! >"+pidFile+"; wait")
	if err == nil {
		t.Fatal("a command past its timeout returned no error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("returned after %s, want soon after the 500ms timeout", d)
	}
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the background sleep (pid %d) outlived the timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
