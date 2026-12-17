package exec

import (
	"fmt"
	"path/filepath"
	"slices"
)

// rootList returns the current roots. Callers must not modify the slice.
func (s *Source) rootList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.roots
}

// writeList returns the directories a command may write: the roots plus
// Config.WritePaths. Callers must not modify the slice.
func (s *Source) writeList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.write
}

// AddRoot widens the source to dir mid-session. From the next call, a
// command may write under dir, and a workdir or path argument may name it.
// Commands with no workdir still run in the first root, and an allowlisted
// command keeps the Dir it was built with. Adding a directory that is
// already a root does nothing and succeeds.
func (s *Source) AddRoot(dir string) error {
	real, err := resolveRoot(dir)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.roots, real) {
		return nil
	}
	s.roots = append(slices.Clip(s.roots), real)
	s.write = append([]string{real}, s.write...)
	return nil
}

// RemoveRoot undoes AddRoot for dir. It refuses a root the source was built
// with. A directory that isn't a root is not an error. A command already
// running keeps the policy it started with.
func (s *Source) RemoveRoot(dir string) error {
	real, err := resolveRoot(dir)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.roots, real)
	if i < 0 {
		return nil
	}
	if i < s.base {
		return fmt.Errorf("exec: %s is a configured root and can't be removed", dir)
	}
	s.roots = slices.Delete(slices.Clone(s.roots), i, i+1)
	if j := slices.Index(s.write, real); j >= 0 {
		s.write = slices.Delete(slices.Clone(s.write), j, j+1)
	}
	return nil
}

// resolveRoot makes dir absolute and resolves its symlinks, as NewSource does
// for Config.Roots. Containment checks compare resolved paths.
func resolveRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("exec: resolve root %s: %w", dir, err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("exec: resolve root %s: %w", dir, err)
	}
	return real, nil
}

// AddRoot widens the tools to dir mid-session. It implements host.RootAdder,
// and Source.AddRoot describes the contract.
func (e *Extension) AddRoot(dir string) error { return e.src.AddRoot(dir) }

// RemoveRoot undoes AddRoot. It implements host.RootAdder, and
// Source.RemoveRoot describes the contract.
func (e *Extension) RemoveRoot(dir string) error { return e.src.RemoveRoot(dir) }
