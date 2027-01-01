package git

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

// ChangedThisTurn reports whether any file differs from when the turn
// started. It counts what TurnDiff counts, whichever tool, command or
// sub-agent wrote the file. Edits that the user makes during the turn count
// too. A file that git ignores doesn't. It changes nothing, so the turn's own
// diff is the same afterwards.
//
// An error means that it can't tell. Some root is in no repository, a snapshot
// failed, or no turn has started.
func (e *Extension) ChangedThisTurn(ctx context.Context) (bool, error) {
	e.mu.Lock()
	before := maps.Clone(e.before)
	e.mu.Unlock()
	if before == nil {
		return false, fmt.Errorf("git: no turn has started")
	}
	return e.src.changedSince(ctx, before)
}

// changedSince compares every repository with before, or with where it stood
// when it appeared during the turn.
func (s *Source) changedSince(ctx context.Context, before map[string]string) (bool, error) {
	s.look(ctx)
	s.mu.RLock()
	start := maps.Clone(s.found)
	s.mu.RUnlock()
	if start == nil {
		start = map[string]string{}
	}
	maps.Copy(start, before)
	after := s.snapshots(ctx)
	var unknown error
	var covered []string
	for _, r := range s.repoList() {
		covered = append(covered, r.roots...)
		b, a := start[r.top], after[r.top]
		if b == "" || a == "" {
			unknown = fmt.Errorf("git: couldn't record %s", r.top)
			continue
		}
		if b == a {
			continue
		}
		d, err := r.diffTrees(ctx, b, a)
		if err != nil {
			unknown = err
			continue
		}
		if d.Files > 0 {
			return true, nil
		}
	}
	for _, root := range s.expand(ctx, s.rootList()) {
		if !slices.Contains(covered, root) {
			return false, fmt.Errorf("git: %s is %w", root, ErrNoRepository)
		}
	}
	return false, unknown
}
