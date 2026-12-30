package git

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (s *Source) rootList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.roots
}

func (s *Source) repoList() []*repository {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.repos
}

// AddRoot widens the source to dir mid-session. If dir is in a repository, the
// tools and the turn's diff cover it from the next step. If it isn't, they do
// once it is, such as after git worktree add or git init there. A repository's
// short name can change when another joins it, and the tool definitions have
// the current names. Adding a directory twice does nothing and succeeds.
//
// If dir is in no repository, the ones directly inside it count, so one folder
// can hold a checkout per task. Config.Roots don't work that way. A folder of
// every project the user has would make each turn record all of them.
func (s *Source) AddRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("git: add root %s: %w", dir, err)
	}
	s.mu.Lock()
	if slices.Contains(s.roots, abs) {
		s.mu.Unlock()
		return nil
	}
	s.roots = append(slices.Clip(s.roots), abs)
	s.mu.Unlock()
	s.look(context.Background())
	return nil
}

// RemoveRoot undoes AddRoot for dir. It refuses a root from Config.Roots, and a
// directory that isn't a root is not an error.
func (s *Source) RemoveRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("git: remove root %s: %w", dir, err)
	}
	if slices.Contains(s.cfg.Roots, abs) {
		return fmt.Errorf("git: %s is a configured root and can't be removed", dir)
	}
	defer s.tell(s.repoList()) // after finding is unlocked, since Tools takes it
	s.finding.Lock()
	defer s.finding.Unlock()
	s.mu.Lock()
	i := slices.Index(s.roots, abs)
	if i >= 0 {
		s.roots = slices.Delete(slices.Clone(s.roots), i, i+1)
	}
	roots := s.roots
	s.mu.Unlock()
	if i < 0 {
		return nil
	}
	repos, _ := findRepos(context.Background(), s.bin, s.expand(context.Background(), roots))
	s.mu.Lock()
	s.repos = repos
	s.mu.Unlock()
	return nil
}

// refresh looks for a repository in each root that had none, and drops one
// whose directory is gone. When every root is in a repository it runs no git.
func (s *Source) refresh(ctx context.Context) {
	s.finding.Lock()
	defer s.finding.Unlock()
	roots, old := s.expand(ctx, s.rootList()), s.repoList()
	covered := map[string]bool{}
	for _, r := range old {
		for _, root := range r.roots {
			covered[root] = true
		}
	}
	gone := slices.ContainsFunc(old, func(r *repository) bool {
		return slices.ContainsFunc(r.roots, func(root string) bool { _, err := os.Stat(root); return err != nil })
	})
	if !gone && !slices.ContainsFunc(roots, func(root string) bool {
		if covered[root] {
			return false
		}
		_, err := os.Stat(root)
		if err != nil {
			return false
		}
		_, err = workTree(ctx, s.bin, root)
		return err == nil
	}) {
		return
	}
	repos, _ := findRepos(ctx, s.bin, roots) // no repository is an empty list
	found := map[string]string{}
	for _, r := range repos {
		if slices.ContainsFunc(old, func(o *repository) bool { return o.top == r.top }) {
			continue
		}
		if tree := r.baseline(ctx); tree != "" {
			found[r.top] = tree
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos = repos
	if s.found == nil {
		s.found = map[string]string{}
	}
	maps.Copy(s.found, found)
}

// expand replaces an added root that is in no repository with the directories
// in it that have a .git, if there are any.
func (s *Source) expand(ctx context.Context, roots []string) []string {
	var out []string
	for _, root := range roots {
		inside := []string{root}
		if !slices.Contains(s.cfg.Roots, root) {
			if _, err := workTree(ctx, s.bin, root); err != nil {
				if found, _ := filepath.Glob(filepath.Join(globEscape(root), "*", ".git")); len(found) > 0 {
					inside = nil
					for _, f := range found {
						inside = append(inside, filepath.Dir(f))
					}
				}
			}
		}
		out = append(out, inside...)
	}
	return out
}

var globEscape = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace

// baseline is where the turn's diff starts for a repository that just
// appeared. A clone or a linked worktree brought its files along, so they are
// the start as they are now. Any other repository is a new project, and all of
// its files are new, even when the command that ran git init also committed. A
// clone has a remote, and a linked worktree has a file for .git. It returns ""
// when git fails.
func (r *repository) baseline(ctx context.Context) string {
	info, err := os.Stat(filepath.Join(r.top, ".git"))
	if err == nil && info.IsDir() {
		if remotes, err := r.git.run(ctx, nil, "remote"); err == nil && strings.TrimSpace(remotes) == "" {
			return emptyTree
		}
	}
	tree, err := r.snapshot(ctx)
	if err != nil {
		return ""
	}
	return tree
}

// look refreshes the repositories, and says so when they changed, because the
// tool definitions list them. Tools calls refresh instead. The host is listing
// tools then, and holds the lock that changed takes.
func (s *Source) look(ctx context.Context) {
	defer s.tell(s.repoList())
	s.refresh(ctx)
}

func (s *Source) tell(before []*repository) {
	if s.changed != nil && !slices.Equal(before, s.repoList()) {
		s.changed()
	}
}

// startTurn records every repository, for endTurn.
func (s *Source) startTurn(ctx context.Context) map[string]string {
	s.look(ctx)
	s.mu.Lock()
	s.found = nil
	s.mu.Unlock()
	return s.snapshots(ctx)
}

// endTurn reports what changed since startTurn returned before. It is false
// when there was nothing to compare.
func (s *Source) endTurn(ctx context.Context, before map[string]string) (TurnDiff, bool) {
	s.look(ctx)
	s.mu.Lock()
	start := maps.Clone(s.found)
	s.found = nil
	s.mu.Unlock()
	if start == nil {
		start = map[string]string{}
	}
	maps.Copy(start, before)
	if len(start) == 0 {
		return TurnDiff{}, false
	}
	after := s.snapshots(ctx)
	if len(after) == 0 {
		return TurnDiff{}, false
	}
	return s.since(ctx, start, after), true
}

// AddRoot widens the tools to dir mid-session. It implements host.RootAdder,
// and Source.AddRoot describes the contract.
func (e *Extension) AddRoot(dir string) error { return e.src.AddRoot(dir) }

// RemoveRoot undoes AddRoot. It implements host.RootAdder, and
// Source.RemoveRoot describes the contract.
func (e *Extension) RemoveRoot(dir string) error { return e.src.RemoveRoot(dir) }
