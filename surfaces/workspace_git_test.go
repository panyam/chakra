package surfaces

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	xexec "github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/ext/git"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

func TestWorkspaceGitCoversEveryRoot(t *testing.T) {
	plain, lib, app := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{lib, app} {
		if out, err := exec.Command("git", "-C", d, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, c := range []struct {
		name  string
		roots []string
		want  []string // the repositories git names, nil for none yet
	}{
		{"two repositories", []string{lib, app}, []string{lib, app}},
		{"a folder outside git first", []string{plain, app}, []string{app}},
		{"no repository", []string{plain}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			exts, err := WorkspaceExtensions(WorkspaceConfig{Roots: c.roots, CheckpointStore: t.TempDir(), Git: &git.Config{}})
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(exts, func(e host.Extension) bool { return e.Name() == "git" })
			if i < 0 {
				t.Fatal("no git extension")
			}
			src, err := exts[i].Tools()
			if err != nil {
				t.Fatal(err)
			}
			defs, err := src.Tools(context.Background())
			if err != nil || (len(defs) > 0) != (c.want != nil) {
				t.Fatalf("git offers %d tools (%v), want some = %v", len(defs), err, c.want != nil)
			}
			if c.want == nil {
				return
			}
			res, err := src.Call(context.Background(), "git_status", nil)
			if err != nil || res.IsError {
				t.Fatalf("%v %+v", err, res)
			}
			if got := strings.Count(res.Content[0].Text, "## No commits yet"); got != len(c.want) {
				t.Errorf("status covers %d repositories, want %d:\n%s", got, len(c.want), res.Content[0].Text)
			}
			for _, w := range c.want {
				if len(c.want) > 1 && !strings.Contains(res.Content[0].Text, "=== "+filepath.Base(w)) {
					t.Errorf("status has no heading for %s:\n%s", w, res.Content[0].Text)
				}
			}
		})
	}
}

// A linked worktree's commits go to the original repository, outside the
// session's folder. The sandbox has to allow them, and still has to protect
// that repository's hooks, config and files.
func TestTheSandboxLetsALinkedWorktreeCommit(t *testing.T) {
	if runtime.GOOS != "darwin" || !canSandbox() {
		t.Skip("needs sandbox-exec")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, wt := filepath.Join(base, "main"), filepath.Join(base, "fix")
	for _, args := range [][]string{
		{"init", "-qb", "main", main},
		{"-C", main, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", main, "worktree", "add", "-q", "-b", "fix", wt},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	command := func(name string, argv ...string) xexec.CommandSpec {
		return xexec.CommandSpec{Name: name, Argv: argv, Description: name}
	}
	exts, err := WorkspaceExtensions(WorkspaceConfig{Roots: []string{wt}, NoCheckpoint: true, Exec: &xexec.Config{
		WritePaths: []string{}, // the default has the temp dir, where this test's folders are
		Commands: []xexec.CommandSpec{
			command("commit", "git", "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "from the worktree"),
			command("hook", "touch", filepath.Join(main, ".git", "hooks", "pre-commit")),
			command("config", "git", "config", "core.editor", "x"),
			command("checkout", "touch", filepath.Join(main, "a.txt")),
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(exts, func(e host.Extension) bool { return e.Name() == "exec" })
	src, err := exts[i].Tools()
	if err != nil {
		t.Fatal(err)
	}
	for name, ok := range map[string]bool{"commit": true, "hook": false, "config": false, "checkout": false} {
		res, err := src.Call(context.Background(), "run_"+name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(res.Content[0].Text, " exited 0 "); got != ok {
			t.Errorf("%s worked = %v, want %v: %s", name, got, ok, res.Content[0].Text)
		}
	}
	if out, err := exec.Command("git", "-C", main, "log", "--format=%s", "fix").Output(); err != nil || !strings.Contains(string(out), "from the worktree") {
		t.Errorf("log of fix = %q, %v", out, err)
	}
}

// scripted runs one turn of a workspace session on root. The model makes these
// calls, one per step. It returns the app and the tools each request offered.
func scripted(t *testing.T, root string, commands map[string][]string, calls ...agent.ToolCall) (*host.App, [][]string) {
	t.Helper()
	ec := &xexec.Config{Sandbox: xexec.Unconfined()}
	for name, argv := range commands {
		ec.Commands = append(ec.Commands, xexec.CommandSpec{Name: name, Argv: argv, Description: name})
	}
	exts, err := WorkspaceExtensions(WorkspaceConfig{Roots: []string{root}, CheckpointStore: t.TempDir(), Git: &git.Config{}, Exec: ec})
	if err != nil {
		t.Fatal(err)
	}
	var turns []chakratest.StubTurn
	for i, c := range calls {
		c.ID = fmt.Sprint("c", i)
		turns = append(turns, chakratest.StubTurn{ToolCalls: []agent.ToolCall{c}})
	}
	stub := chakratest.NewStubProvider(append(turns, chakratest.StubTurn{Text: "done"})...)
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test", Roots: []string{root}, Approval: &host.ApprovalConfig{Mode: "allow"}}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithExtension(exts...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	var offered [][]string
	reqs := stub.Requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		if m.Role == agent.RoleTool {
			t.Logf("tool said: %.300s", m.Text)
		}
	}
	for _, req := range reqs {
		var names []string
		for _, d := range req.Tools {
			names = append(names, d.Name)
		}
		offered = append(offered, names)
	}
	return app, offered
}

func toolCall(name string, args map[string]string) agent.ToolCall {
	b, _ := json.Marshal(args)
	return agent.ToolCall{Name: name, Args: core.NewRawJSON(b)}
}

func diffOf(t *testing.T, app *host.App) string {
	t.Helper()
	res, err := app.Dispatch(context.Background(), "/diff")
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(res)
}

// The model starts in one checkout, adds a folder beside it, makes a worktree
// there with git, and edits and commits in it.
func TestASessionWorksInAWorktreeItMade(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, wt := filepath.Join(base, "calc"), filepath.Join(base, "calc-fix")
	id := []string{"-c", "user.name=T", "-c", "user.email=t@example.com"}
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-qb", "main"}, {"add", "-A"}, append(slices.Clone(id), "commit", "-qm", "first")} {
		if out, err := exec.Command("git", append([]string{"-C", main}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	app, _ := scripted(t, main, map[string][]string{
		"worktree": {"git", "worktree", "add", "-q", "-b", "fix", "../calc-fix"},
		"commit":   append(append([]string{"git", "-C", "../calc-fix"}, id...), "commit", "-qam", "fixed"),
	},
		toolCall("add_folder", map[string]string{"path": wt}),
		toolCall("run_worktree", map[string]string{}),
		toolCall("apply_patch", map[string]string{"input": "*** Begin Patch\n*** Update File: ../calc-fix/a.txt\n-one\n+FIXED\n*** End Patch"}),
		toolCall("run_commit", map[string]string{}),
	)
	if got := diffOf(t, app); !strings.Contains(got, "changed 1 file ") || !strings.Contains(got, "+FIXED") {
		t.Errorf("/diff = %s, want the one edit in the worktree", got)
	}
	if b, _ := os.ReadFile(filepath.Join(main, "a.txt")); string(b) != "one\n" {
		t.Errorf("the user's checkout changed: %q", b)
	}
	if out, err := exec.Command("git", "-C", main, "log", "-1", "--format=%s", "fix").Output(); err != nil || string(out) != "fixed\n" {
		t.Errorf("last commit on fix = %q, %v", out, err)
	}
}

func TestGitToolsAppearAfterGitInit(t *testing.T) {
	dir := t.TempDir()
	app, offered := scripted(t, dir, map[string][]string{"init": {"git", "init", "-q"}},
		toolCall("run_init", map[string]string{}),
		toolCall("apply_patch", map[string]string{"input": "*** Begin Patch\n*** Add File: hello.go\n+package hello\n*** End Patch"}),
	)
	for i, want := range []bool{false, true, true} {
		if got := slices.Contains(offered[i], "git_status"); got != want {
			t.Errorf("step %d offered git_status = %v, want %v", i+1, got, want)
		}
	}
	if got := diffOf(t, app); !strings.Contains(got, "+package hello") {
		t.Errorf("/diff = %s, want the new file", got)
	}
}
