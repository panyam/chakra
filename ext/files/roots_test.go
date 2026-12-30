package files

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func tempRoot(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAddRootAdmitsPathsUnderIt(t *testing.T) {
	s, _ := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	sib := tempRoot(t)
	p := write(t, sib, "notes.txt", "from the sibling")

	if got, isErr := call(t, s, "read_file", map[string]any{"path": p}); !isErr {
		t.Fatalf("read before AddRoot = %q, want a refusal", got)
	}
	if err := s.AddRoot(sib); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	got, isErr := call(t, s, "read_file", map[string]any{"path": p})
	if isErr || !strings.Contains(got, "from the sibling") {
		t.Fatalf("read after AddRoot = %q (isErr %v), want the file's content", got, isErr)
	}
	listed, _ := call(t, s, "list_files", map[string]any{})
	if !strings.Contains(listed, p) {
		t.Fatalf("list_files after AddRoot = %q, want it to include %s", listed, p)
	}
}

func TestAddRootTwiceKeepsOneRoot(t *testing.T) {
	s, _ := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	sib := tempRoot(t)
	for range 2 {
		if err := s.AddRoot(sib); err != nil {
			t.Fatalf("AddRoot: %v", err)
		}
	}
	if n := len(s.rootList()); n != 2 {
		t.Fatalf("roots = %d, want 2", n)
	}
}

func TestAddRootRefusesAMissingDirectory(t *testing.T) {
	s, root := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	if err := s.AddRoot(filepath.Join(root, "nope")); err == nil {
		t.Fatal("AddRoot on a missing directory succeeded")
	}
	if n := len(s.rootList()); n != 1 {
		t.Fatalf("roots = %d, want 1", n)
	}
}

func TestRemoveRootUndoesAddRoot(t *testing.T) {
	s, _ := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	sib := tempRoot(t)
	p := write(t, sib, "notes.txt", "x")
	if err := s.AddRoot(sib); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRoot(sib); err != nil {
		t.Fatalf("RemoveRoot: %v", err)
	}
	if got, isErr := call(t, s, "read_file", map[string]any{"path": p}); !isErr {
		t.Fatalf("read after RemoveRoot = %q, want a refusal", got)
	}
	if err := s.RemoveRoot(sib); err != nil {
		t.Fatalf("RemoveRoot of a directory that isn't a root: %v", err)
	}
}

func TestRemoveRootRefusesAConfiguredRoot(t *testing.T) {
	s, root := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	if err := s.RemoveRoot(root); err == nil {
		t.Fatal("RemoveRoot on the configured root succeeded")
	}
	if n := len(s.rootList()); n != 1 {
		t.Fatalf("roots = %d, want 1", n)
	}
}

// Run under -race. A tool call reads the roots while /add-dir changes them.
func TestAddRootDuringToolCalls(t *testing.T) {
	s, root := newTestSource(t)
	t.Cleanup(func() { _ = s.Close() })
	p := write(t, root, "a.txt", "a")
	sibs := []string{tempRoot(t), tempRoot(t), tempRoot(t)}

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 50 {
			call(t, s, "read_file", map[string]any{"path": p})
			call(t, s, "list_files", map[string]any{})
		}
	})
	wg.Go(func() {
		for _, d := range sibs {
			if err := s.AddRoot(d); err != nil {
				t.Errorf("AddRoot: %v", err)
			}
		}
		if err := s.RemoveRoot(sibs[1]); err != nil {
			t.Errorf("RemoveRoot: %v", err)
		}
	})
	wg.Wait()
	if n := len(s.rootList()); n != 3 {
		t.Fatalf("roots = %d, want 3", n)
	}
}

// A model writes the path it gave git worktree add, which starts at the first
// root.
func TestARelativePathReachesAnotherRoot(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"main", "fix/sub", "secret"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src, err := NewSource(Config{Roots: []string{filepath.Join(base, "main")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := src.resolve("../fix/sub/a.go"); err == nil {
		t.Fatal("../fix resolved before it was a root")
	}
	if err := src.AddRoot(filepath.Join(base, "fix")); err != nil {
		t.Fatal(err)
	}
	r, rel, err := src.resolve("../fix/sub/a.go")
	if err != nil || r.abs(rel) != filepath.Join(base, "fix/sub/a.go") {
		t.Errorf("resolve = %v %q, %v", r, rel, err)
	}
	for _, p := range []string{"../secret/a", "../fix/../secret/a", "../fixes/a", ".."} {
		if _, _, err := src.resolve(p); err == nil {
			t.Errorf("%s resolved, want a refusal", p)
		}
	}
}
