package git

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestDataDirs(t *testing.T) {
	main, err := filepath.EvalSymlinks(repoAt(t, "calc"))
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(filepath.Dir(main), "calc-fix")
	sh(t, main, "worktree", "add", "-q", "-b", "fix", wt)
	write(t, main, "sub/b.txt", "b\n")
	in := func(names ...string) (out []string) {
		for _, n := range names {
			out = append(out, filepath.Join(main, ".git", n))
		}
		return out
	}
	for _, c := range []struct {
		name  string
		roots []string
		want  []string
	}{
		{"a whole repository", []string{main}, nil},
		{"a linked worktree", []string{wt}, in("objects", "refs", "logs", "worktrees")},
		{"a folder inside a repository", []string{filepath.Join(main, "sub")}, in("objects", "refs", "logs", "worktrees")},
		{"a worktree beside its repository", []string{wt, main}, nil},
		{"outside git", []string{t.TempDir()}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := DataDirs(context.Background(), c.roots...); !slices.Equal(got, c.want) {
				t.Errorf("DataDirs = %q, want %q", got, c.want)
			}
		})
	}
}
