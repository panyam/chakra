//go:build exec_live

package exec

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
)

// The agent's own environment still has the keys, and a command can't read it
// from /proc.
func TestLiveACommandCannotReadTheAgentsEnvironment(t *testing.T) {
	const secret = "sk-live-probe"
	if os.Getenv("LIVE_PROBE_API_KEY") == "" {
		// A process shows the environment it started with, so start again.
		cmd := osexec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "LIVE_PROBE_API_KEY="+secret)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	src, err := NewSource(Config{Roots: []string{workspace(t)}, Shell: &ShellConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("echo started; env; cat /proc/%d/environ", os.Getpid())
	res, err := src.Call(context.Background(), ShellTool, map[string]any{"command": []any{"sh", "-c", script}})
	if err != nil {
		t.Fatal(err)
	}
	if out := res.Content[0].Text; !strings.Contains(out, "started") || strings.Contains(out, secret) {
		t.Errorf("started = %v, and the key was readable = %v", strings.Contains(out, "started"), strings.Contains(out, secret))
	}
}
