package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func TestArgsFor(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a.go", "sub/b.go", "sub/c.go", "sub/d.md", "only/x.md"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewSource(Config{Roots: []string{root}, Sandbox: Unconfined(), Commands: []CommandSpec{{Name: "fmt", Argv: []string{"true"}, Description: "d"}}})
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range []string{"a.go", "sub/b.go", "sub/c.go", "sub/d.md", "sub/gone.go", "only/gone.go"} {
		files = append(files, filepath.Join(root, f))
	}
	for _, tc := range []struct {
		args, exts, files []string
		want              string
	}{
		{[]string{"{file}"}, []string{".go"}, files, "[[./a.go] [./sub/b.go] [./sub/c.go]]"},
		{[]string{"-l", "{dir}"}, []string{".go"}, files, "[[-l ./.] [-l ./sub]]"},
		{[]string{"all"}, []string{".go"}, files, "[[all]]"},
		{[]string{"all"}, []string{".ts"}, files, "[]"},
		{[]string{"{file}"}, nil, []string{"/elsewhere/a.go"}, "[]"},
	} {
		got, err := s.ArgsFor("fmt", tc.args, tc.exts, tc.files)
		if err != nil || fmt.Sprint(got) != tc.want {
			t.Errorf("ArgsFor(%q, %q) = %v, %v, want %s", tc.args, tc.exts, got, err, tc.want)
		}
	}
	if _, err := s.ArgsFor("nope", nil, nil, nil); err == nil {
		t.Error("an unknown command has arguments")
	}
}
