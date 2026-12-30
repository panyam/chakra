package surfaces

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/ext/git"
	"github.com/panyam/chakra/host"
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
		want  []string // the repositories git names, nil for no git tools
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
			if (i >= 0) != (c.want != nil) {
				t.Fatalf("git extension at %d, want one = %v", i, c.want != nil)
			}
			if i < 0 {
				return
			}
			src, err := exts[i].Tools()
			if err != nil {
				t.Fatal(err)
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
