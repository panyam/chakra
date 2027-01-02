package git

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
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

// changedSince reports whether any repository has a changed file.
func (s *Source) changedSince(ctx context.Context, before map[string]string) (bool, error) {
	changed := false
	err := s.eachChanged(ctx, before, func(r *repository, b, a string) (bool, error) {
		d, err := r.diffTrees(ctx, b, a)
		changed = err == nil && d.Files > 0
		return changed, err
	})
	return changed, err
}

// eachChanged calls f for every repository whose tree differs from before, or
// from where it stood when it appeared during the turn. f stops it by returning
// true, and then there is no error. Otherwise an error says what couldn't be
// compared.
func (s *Source) eachChanged(ctx context.Context, before map[string]string, f func(r *repository, before, after string) (bool, error)) error {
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
		stop, err := f(r, b, a)
		if err != nil {
			unknown = err
			continue
		}
		if stop {
			return nil
		}
	}
	for _, root := range s.expand(ctx, s.rootList()) {
		if !slices.Contains(covered, root) {
			return fmt.Errorf("git: %s is %w", root, ErrNoRepository)
		}
	}
	return unknown
}

// ChangedFiles lists the files that differ from when the turn started, as
// absolute paths in order. A deleted file is listed too. It counts what
// ChangedThisTurn counts, and has the same errors.
func (e *Extension) ChangedFiles(ctx context.Context) ([]string, error) {
	e.mu.Lock()
	before := maps.Clone(e.before)
	e.mu.Unlock()
	if before == nil {
		return nil, fmt.Errorf("git: no turn has started")
	}
	var out []string
	err := e.src.eachChanged(ctx, before, func(r *repository, b, a string) (bool, error) {
		names, err := r.changedNames(ctx, b, a)
		out = append(out, names...)
		return false, err
	})
	slices.Sort(out)
	return slices.Compact(out), err
}

// changedNames lists the files that differ between two trees. A rename counts
// as a deletion and a new file, so both paths are there.
func (r *repository) changedNames(ctx context.Context, before, after string) ([]string, error) {
	args := append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", before, after, "--"}, r.scope()...)
	out, err := r.in(r.top).run(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Split(out, "\x00") {
		if n != "" {
			names = append(names, filepath.Join(r.top, filepath.FromSlash(n)))
		}
	}
	return names, nil
}
