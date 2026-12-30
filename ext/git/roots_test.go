package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/panyam/chakra/host"
)

var _ host.RootAdder = (*Extension)(nil)

// step lists the tools, as the host does before each model call.
func step(t *testing.T, x *Extension) string {
	t.Helper()
	defs, err := x.src.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return names(defs)
}

func start(t *testing.T, cfg Config) *Extension {
	t.Helper()
	x, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.TurnStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestATurnsDiffCoversAWorktreeTheModelMade(t *testing.T) {
	main := repoAt(t, "calc")
	x := start(t, Config{Roots: []string{main}})
	wt := filepath.Join(filepath.Dir(main), "calc-fix")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := x.AddRoot(wt); err != nil {
		t.Fatal(err)
	}
	step(t, x)
	sh(t, main, "worktree", "add", "-q", "-b", "fix", wt)
	step(t, x)
	write(t, wt, "a.txt", "one\nFIXED\n")
	sh(t, wt, "commit", "-qam", "fix")
	out, isErr := call(t, x.src, "git_status", nil)
	if isErr {
		t.Fatal(out)
	}
	has(t, "status", out, "=== calc (", "=== calc-fix (", "## fix")

	x.TurnEnd(context.Background(), nil, nil)
	d := x.LastTurn()
	if len(d.Repos) != 1 || d.Repos[0].Name != "calc-fix" {
		t.Fatalf("turn changed %+v, want only calc-fix", d.Repos)
	}
	has(t, "/diff", d.Patch, "=== calc-fix (", "+FIXED")
}

func TestOneAddedFolderHoldsSeveralWorktrees(t *testing.T) {
	main := repoAt(t, "calc")
	x := start(t, Config{Roots: []string{main}})
	all := filepath.Join(filepath.Dir(main), "calc [wt]")
	if err := os.Mkdir(all, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := x.AddRoot(all); err != nil {
		t.Fatal(err)
	}
	step(t, x)
	for _, n := range []string{"one", "two"} {
		sh(t, main, "worktree", "add", "-q", "-b", n, filepath.Join(all, n))
		step(t, x)
		write(t, filepath.Join(all, n), "a.txt", "fixed "+n+"\n")
	}
	x.TurnEnd(context.Background(), nil, nil)
	d := x.LastTurn()
	if len(d.Repos) != 2 {
		t.Errorf("turn changed %d repositories, want 2: %+v", len(d.Repos), d.Repos)
	}
	has(t, "/diff", d.Patch, "=== one (", "+fixed one", "=== two (", "+fixed two")
	sh(t, main, "worktree", "remove", "--force", filepath.Join(all, "one"))
	step(t, x)
	out, _ := call(t, x.src, "git_status", nil)
	has(t, "status", out, "=== two (")
	hasNot(t, "status", out, "=== one (")
}

// One command often does both, so no step sees the repository without a commit.
func TestARepositoryMadeAndCommittedInOneCommand(t *testing.T) {
	dir := t.TempDir()
	x := start(t, Config{Roots: []string{dir}, AllowNone: true})
	step(t, x)
	write(t, dir, "hello.go", "package hello\n")
	sh(t, dir, "init", "-q")
	sh(t, dir, "add", "-A")
	sh(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "first")
	step(t, x)
	x.TurnEnd(context.Background(), nil, nil)
	has(t, "/diff", x.LastTurn().Patch, "+package hello")
}

func TestARepositoryMadeDuringATurn(t *testing.T) {
	dir := t.TempDir()
	x := start(t, Config{Roots: []string{dir}, AllowNone: true})
	if got := step(t, x); got != "" {
		t.Fatalf("a folder outside git offers %s", got)
	}
	if out, isErr := call(t, x.src, "git_status", nil); !isErr {
		t.Fatalf("status = %q, want an error", out)
	} else {
		has(t, "status", out, "no git repository yet")
	}
	write(t, dir, "hello.go", "package hello\n")
	sh(t, dir, "init", "-q")
	has(t, "tools", step(t, x), "git_status", "git_diff", "git_log")
	sh(t, dir, "add", "-A")
	sh(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "first")
	x.TurnEnd(context.Background(), nil, nil)
	has(t, "/diff", x.LastTurn().Patch, "+package hello")
}

// A clone brings files the turn didn't write.
func TestAClonedRepositoryIsNotAChange(t *testing.T) {
	from, dir := repoAt(t, "lib"), t.TempDir()
	x := start(t, Config{Roots: []string{dir}, AllowNone: true})
	sh(t, dir, "clone", "-q", from, ".")
	step(t, x)
	x.TurnEnd(context.Background(), nil, nil)
	if d := x.LastTurn(); !d.Empty() {
		t.Errorf("turn = %+v, want no change", d)
	}
}

func TestRemoveRootUndoesAddRoot(t *testing.T) {
	a, b := repoAt(t, "a"), repoAt(t, "b")
	x := start(t, Config{Roots: []string{a}})
	if err := x.AddRoot(b); err != nil {
		t.Fatal(err)
	}
	if n := len(x.src.repoList()); n != 2 {
		t.Fatalf("%d repositories after AddRoot, want 2", n)
	}
	if err := x.RemoveRoot(b); err != nil {
		t.Fatal(err)
	}
	if _, err := x.src.named("b"); err == nil {
		t.Error("b is still there after RemoveRoot")
	}
	if err := x.RemoveRoot(a); err == nil {
		t.Error("RemoveRoot took a configured root")
	}
}

func TestARemovedWorktreeIsDropped(t *testing.T) {
	main := repoAt(t, "calc")
	wt := filepath.Join(filepath.Dir(main), "calc-fix")
	sh(t, main, "worktree", "add", "-q", "-b", "fix", wt)
	x := start(t, Config{Roots: []string{main}})
	if err := x.AddRoot(wt); err != nil {
		t.Fatal(err)
	}
	sh(t, main, "worktree", "remove", wt)
	step(t, x)
	if out, isErr := call(t, x.src, "git_status", nil); isErr {
		t.Error(out)
	} else {
		hasNot(t, "status", out, "calc-fix")
	}
}
