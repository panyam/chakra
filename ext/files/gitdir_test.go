package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Git runs its hooks outside any sandbox, so no tool that changes a file
// reaches into .git.
func TestWritesStayOutOfGit(t *testing.T) {
	s, root := newTestSource(t)
	hook := write(t, root, ".git/hooks/pre-push", "old\n")
	if err := os.Symlink(".git", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for tool, args := range map[string]map[string]any{
		"write_file":  {"path": ".git/hooks/pre-commit", "content": "x"},
		"edit_file":   {"path": ".git/hooks/pre-push", "expect_hash": Hash("old\\n"), "edits": []any{map[string]any{"old": "old", "new": "new"}}},
		"delete_file": {"path": ".git/hooks/pre-push", "expect_hash": Hash("old\n")},
		"apply_patch": {"input": "*** Begin Patch\n*** Add File: .git/hooks/pre-commit\n+x\n*** End Patch\n"},
	} {
		if text, isErr := call(t, s, tool, args); !isErr || !strings.Contains(text, "git's own data") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	for _, path := range []string{"link/hooks/pre-commit", ".GIT/hooks/pre-commit", ".git/new/deep/file", filepath.Join(root, ".git", "config")} {
		if text, isErr := call(t, s, "write_file", map[string]any{"path": path, "content": "x"}); !isErr || !strings.Contains(text, "git's own data") {
			t.Errorf("write_file %s: %s", path, text)
		}
	}
	if got := readFile(t, hook); got != "old\n" {
		t.Errorf("the hook changed to %q", got)
	}
	for _, path := range []string{".gitignore", ".github/workflows/ci.yml"} {
		if text, isErr := call(t, s, "write_file", map[string]any{"path": path, "content": "x"}); isErr {
			t.Errorf("write_file %s was refused: %s", path, text)
		}
	}
	if text, isErr := call(t, s, "read_file", map[string]any{"path": ".git/hooks/pre-push"}); isErr {
		t.Errorf("read_file was refused: %s", text)
	}
}
