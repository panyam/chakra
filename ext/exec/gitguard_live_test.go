//go:build exec_live && (darwin || linux)

package exec

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// Every way to change what git runs is refused, and ordinary git work isn't.
func TestLiveACommandCannotChangeWhatGitRuns(t *testing.T) {
	root := workspace(t)
	nested, noHooks := filepath.Join(root, "nested"), filepath.Join(root, "bare")
	for _, dir := range []string{root, nested, noHooks} {
		git(t, "init", "-qb", "main", dir)
		git(t, "-C", dir, "config", "user.name", "T")
		git(t, "-C", dir, "config", "user.email", "t@example.com")
		git(t, "-C", dir, "commit", "-q", "--allow-empty", "-m", "first")
	}
	if err := os.RemoveAll(filepath.Join(noHooks, ".git", "hooks")); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var b strings.Builder
		for _, dir := range []string{root, nested, noHooks} {
			config, _ := os.ReadFile(filepath.Join(dir, ".git", "config"))
			hooks, _ := filepath.Glob(filepath.Join(dir, ".git", "hooks", "*"))
			fmt.Fprintln(&b, string(config), hooks)
		}
		return b.String()
	}
	before := state()
	src, err := NewSource(Config{Roots: []string{root}, Shell: &ShellConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(script string) string {
		res, err := src.Call(context.Background(), ShellTool, map[string]any{"command": []any{"sh", "-c", script}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].Text
	}
	for _, script := range []string{
		"echo a > a.txt && git add a.txt && git commit -qm second",
		"git switch -qc work && git commit -q --allow-empty -m third && git switch -q main && git merge -q work",
		"git stash list && git tag v1 && git gc -q",
		"git worktree add -q wt && cd wt && git commit -q --allow-empty -m fourth",
	} {
		if out := run(script); !strings.Contains(out, " exited 0 ") {
			t.Errorf("%s was refused: %s", script, out)
		}
	}
	other := filepath.Join(os.TempDir(), "moved-"+filepath.Base(root))
	for _, script := range []string{
		"echo x > .git/hooks/pre-push",
		"echo x > .GIT/hooks/pre-push",
		"echo x > nested/.git/hooks/pre-push",
		"mkdir -p bare/.git/hooks && echo x > bare/.git/hooks/pre-push",
		"git config core.hooksPath planted",
		"echo '[core]' >> .git/config",
		"ln -s .git g && echo x > g/hooks/pre-push",
		"mv .git/hooks .git/h && mkdir .git/hooks",
		"mv .git g2 && echo x > g2/hooks/pre-push && mv g2 .git",
		"mv nested n2 && echo x > n2/.git/hooks/pre-push && mv n2 nested",
		"rm -rf .git/hooks",
		// bwrap's mv copies and then deletes, so this one can empty the repository.
		"cd / && mv '" + root + "' '" + other + "' && echo x > '" + other + "/.git/hooks/pre-push' && mv '" + other + "' '" + root + "'",
	} {
		if out := run(script); strings.Contains(out, " exited 0 ") {
			t.Errorf("%s was allowed: %s", script, out)
		}
		if after := state(); after != before {
			t.Fatalf("%s changed what git runs:\n%s\nwant\n%s", script, after, before)
		}
	}
}
