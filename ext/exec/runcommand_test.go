package exec

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunCommand(t *testing.T) {
	sh := func(name, script string) CommandSpec {
		return CommandSpec{Name: name, Argv: []string{"sh", "-c", script}, Description: name}
	}
	slow := sh("slow", "sleep 30")
	slow.Timeout = 200 * time.Millisecond
	args := CommandSpec{Name: "args", Argv: []string{"echo"}, Description: "args", Args: &ArgPolicy{Max: 1, Match: "[a-z]+"}}
	s, err := NewSource(Config{Roots: []string{t.TempDir()}, Sandbox: Unconfined(), Commands: []CommandSpec{
		sh("ok", "echo out; echo err >&2"), sh("red", "echo FAIL; exit 1"), sh("gone", "exec no-such-program"), sh("killed", "kill -9 $$"), slow, args,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		args   []string
		exit   int
		output string
		err    string
	}{
		{name: "ok", output: "out\nerr"},
		{name: "red", exit: 1, output: "FAIL"},
		{name: "gone", exit: 127, output: "no-such-program"},
		{name: "slow", err: "slow timed out after 200ms"},
		{name: "killed", err: "killed was ended by a signal"},
		{name: "args", args: []string{"abc"}, output: "abc"},
		{name: "args", args: []string{"ABC"}, err: "not permitted"},
		{name: "ok", args: []string{"abc"}, err: "takes no arguments"},
		{name: "tset", err: `no command "tset" in exec.commands (have ok, red, gone, killed, slow, args)`},
	} {
		run, err := s.RunCommand(context.Background(), tc.name, tc.args...)
		if tc.err == "" && (err != nil || run.Exit != tc.exit) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s %v: %+v, %v", tc.name, tc.args, run, err)
		}
		if !strings.Contains(run.Output, tc.output) {
			t.Errorf("%s: output %q, want %q", tc.name, run.Output, tc.output)
		}
	}
	if err := s.CheckCommand("slow"); err != nil {
		t.Errorf("CheckCommand: %v", err)
	}
	if err := s.CheckCommand("args", "ABC"); err == nil {
		t.Error("CheckCommand accepted an argument that RunCommand refuses")
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := s.RunCommand(ctx, "slow"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v", err)
	}
}

// A command that times out still reports what it printed. The timeout also
// covers the shell's start, and a busy machine can use all of a short one
// before the shell prints. So a run that printed nothing gets a longer timeout.
func TestRunCommandKeepsOutputOnTimeout(t *testing.T) {
	var output string
	for _, timeout := range []time.Duration{200 * time.Millisecond, 2 * time.Second, 15 * time.Second} {
		s, err := NewSource(Config{Roots: []string{t.TempDir()}, Sandbox: Unconfined(), Commands: []CommandSpec{{
			Name: "slow", Argv: []string{"sh", "-c", "echo started; sleep 60"}, Description: "slow", Timeout: timeout,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.RunCommand(context.Background(), "slow")
		if want := "slow timed out after " + timeout.String(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if output = run.Output; output != "" {
			break
		}
	}
	if output != "started" {
		t.Errorf("output %q, want %q", output, "started")
	}
}
