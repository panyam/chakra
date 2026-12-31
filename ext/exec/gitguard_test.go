package exec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitGuards(t *testing.T) {
	root := workspace(t)
	mk := func(parts ...string) string {
		dir := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	own, nested, linked := mk(".git"), mk("nested", ".git"), mk("linked")
	mk("plain")
	gitdir := filepath.Join(own, "worktrees", "linked")
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := gitGuards([]string{root})
	want := []string{
		filepath.Join(own, "hooks"), filepath.Join(own, "config"),
		filepath.Join(linked, ".git"), filepath.Join(gitdir, "commondir"), filepath.Join(gitdir, "config.worktree"),
		filepath.Join(nested, "hooks"), filepath.Join(nested, "config"),
	}
	if !slices.Equal(got, want) {
		t.Errorf("guards\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := gitGuards([]string{filepath.Join(root, "plain")}); len(got) != 0 {
		t.Errorf("a folder outside git has guards: %v", got)
	}
	if got, want := guardedParents([]string{filepath.Join(nested, "hooks")}, []string{root, "/elsewhere"}), []string{root, filepath.Dir(nested), nested}; !slices.Equal(got, want) {
		t.Errorf("parents = %v, want %v", got, want)
	}
}

// Seatbelt takes the last matching rule, so the denials follow the write
// allow.
func TestSBPLKeepsGuardedPathsReadOnly(t *testing.T) {
	got := buildSBPL(Policy{Write: []string{"/ws"}, DenyWrite: []string{"/ws/.git/hooks"}})
	allow := strings.Index(got, "(allow file-write*")
	for _, rule := range []string{
		`(deny file-write* (subpath "/ws/.git/hooks"))`,
		`(deny file-write-unlink (literal "/ws/.git"))`,
		`(deny file-write-unlink (literal "/ws"))`,
	} {
		if i := strings.Index(got, rule); i < allow {
			t.Errorf("%s is at %d, and the write allow at %d:\n%s", rule, i, allow, got)
		}
	}
}
