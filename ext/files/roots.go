package files

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// rootList returns the current roots. Callers must not modify the slice.
func (s *Source) rootList() []*workspaceRoot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.roots
}

// AddRoot opens dir as one more confined root, so the tools accept paths under
// it from the next call. A relative path still resolves against the first
// root. Adding a directory that is already a root does nothing and succeeds.
func (s *Source) AddRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("files: resolve root %s: %w", dir, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.roots, func(r *workspaceRoot) bool { return r.path == abs }) {
		return nil
	}
	h, err := os.OpenRoot(abs)
	if err != nil {
		return fmt.Errorf("files: open root %s: %w", dir, err)
	}
	s.roots = append(slices.Clip(s.roots), &workspaceRoot{path: abs, h: h})
	return nil
}

// RemoveRoot undoes AddRoot for dir and closes its handle. It refuses a root
// the source was built with. A directory that isn't a root is not an error. A
// tool call that already holds the root may fail with a closed-file error.
func (s *Source) RemoveRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("files: resolve root %s: %w", dir, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.roots, func(r *workspaceRoot) bool { return r.path == abs })
	if i < 0 {
		return nil
	}
	if i < s.base {
		return fmt.Errorf("files: %s is a configured root and can't be removed", dir)
	}
	h := s.roots[i].h
	s.roots = slices.Delete(slices.Clone(s.roots), i, i+1)
	return h.Close()
}

// AddRoot widens the tools to dir mid-session. It implements host.RootAdder,
// and Source.AddRoot describes the contract.
func (e *Extension) AddRoot(dir string) error { return e.src.AddRoot(dir) }

// RemoveRoot undoes AddRoot. It implements host.RootAdder, and
// Source.RemoveRoot describes the contract.
func (e *Extension) RemoveRoot(dir string) error { return e.src.RemoveRoot(dir) }
