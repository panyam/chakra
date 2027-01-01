package files

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// guardedSource guards kept.txt: only its own text may be written to it.
func guardedSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewSource(Config{Roots: []string{root}, Guard: func(c Change) error {
		if c.Path == filepath.Join(root, "kept.txt") && (c.Remove || c.Content != "kept\n") {
			return errors.New("kept.txt is locked")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, root
}

func TestTheGuardRefusesEveryToolThatChangesAFile(t *testing.T) {
	kept := Hash("kept\n")
	patch := func(body string) map[string]any {
		return map[string]any{"input": "*** Begin Patch\n" + body + "\n*** End Patch"}
	}
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
	}{
		"edit":           {"edit_file", map[string]any{"path": "kept.txt", "expect_hash": kept, "edits": []any{map[string]any{"old": "kept", "new": "x"}}}},
		"write":          {"write_file", map[string]any{"path": "kept.txt", "expect_hash": kept, "content": ""}},
		"delete":         {"delete_file", map[string]any{"path": "kept.txt", "expect_hash": kept}},
		"patch":          {"apply_patch", patch("*** Update File: free.txt\n@@\n-free\n+changed\n*** Update File: kept.txt\n@@\n-kept\n+x")},
		"patch delete":   {"apply_patch", patch("*** Update File: free.txt\n@@\n-free\n+changed\n*** Delete File: kept.txt")},
		"patch move":     {"apply_patch", patch("*** Update File: kept.txt\n*** Move to: moved.txt")},
		"absolute path":  {"delete_file", map[string]any{"path": "ABS", "expect_hash": kept}},
		"path with dots": {"delete_file", map[string]any{"path": "a/../kept.txt", "expect_hash": kept}},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := guardedSource(t)
			write(t, root, "kept.txt", "kept\n")
			write(t, root, "free.txt", "free\n")
			if tc.args["path"] == "ABS" {
				tc.args["path"] = filepath.Join(root, "kept.txt")
			}
			text, isErr := call(t, s, tc.tool, tc.args)
			if !isErr || !strings.Contains(text, "kept.txt is locked") {
				t.Errorf("result = %q, want the guard's refusal", text)
			}
			for file, want := range map[string]string{"kept.txt": "kept\n", "free.txt": "free\n"} {
				if got := readFile(t, filepath.Join(root, file)); got != want {
					t.Errorf("%s = %q, want %q", file, got, want)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "moved.txt")); err == nil {
				t.Error("a refused move left its copy")
			}
		})
	}
}

func TestTheGuardSeesTheWholeNewContent(t *testing.T) {
	s, root := guardedSource(t)
	write(t, root, "kept.txt", "kexx\n")
	if text, isErr := call(t, s, "edit_file", map[string]any{"path": "kept.txt", "expect_hash": Hash("kexx\n"), "edits": []any{map[string]any{"old": "xx", "new": "pt"}}}); isErr {
		t.Fatalf("an edit that restores the file was refused: %s", text)
	}
	if text, isErr := call(t, s, "write_file", map[string]any{"path": "free.txt", "content": "x"}); isErr {
		t.Errorf("another file was refused: %s", text)
	}
}
