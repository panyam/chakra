package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/panyam/chakra/host"
)

// ErrNoRepository says that none of Config.Roots is inside a git work tree, so
// there is nothing for the tools to work on. Config.AllowNone accepts that.
var ErrNoRepository = errors.New("not inside a git work tree")

// errNoneYet answers a call made while there is no repository.
var errNoneYet = errors.New("this workspace has no git repository yet")

// repository is one git work tree of the workspace, with the roots that are in it.
type repository struct {
	name  string // what a tool's repo argument and a heading call it
	top   string // the top of the work tree
	roots []string
	git   runner // runs in roots[0]
}

// findRepos groups roots by the work tree they are in, in order, and leaves
// out a root that is in none. Two roots in one repository are one repo, so its
// changes show once.
func findRepos(ctx context.Context, bin string, roots []string) ([]*repository, error) {
	var repos []*repository
	for _, root := range roots {
		top, err := workTree(ctx, bin, root)
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(repos, func(r *repository) bool { return r.top == top }); i >= 0 {
			repos[i].roots = append(repos[i].roots, root)
			continue
		}
		repos = append(repos, &repository{top: top, roots: []string{root}, git: runner{bin: bin, root: root}})
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("git: %s is %w", strings.Join(roots, ", "), ErrNoRepository)
	}
	tops := make([]string, len(repos))
	for i, r := range repos {
		tops[i] = r.top
	}
	for i, n := range host.RootNames(tops) {
		repos[i].name = n
	}
	return repos, nil
}

// in runs git in dir, another directory of the same repo.
func (r *repository) in(dir string) runner {
	g := r.git
	g.root = dir
	return g
}

// scope is the repo's roots as paths from the top of its work tree.
func (r *repository) scope() []string {
	var out []string
	for _, root := range r.roots {
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			real = root
		}
		rel, err := filepath.Rel(r.top, real)
		if err != nil {
			rel = "."
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func (s *Source) names() []string {
	var out []string
	for _, r := range s.repoList() {
		out = append(out, r.name)
	}
	return out
}

// named finds the repo a tool's repo argument means, or nil for an empty one.
func (s *Source) named(name string) (*repository, error) {
	if name == "" {
		return nil, nil
	}
	for _, r := range s.repoList() {
		if r.name == name {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no repository %q in this workspace (have %s)", name, strings.Join(s.names(), ", "))
}

// one is the repo for a tool that works on a single one: the named repo, or
// the only one there is.
func (s *Source) one(name string) (*repository, error) {
	r, err := s.named(name)
	if err != nil || r != nil {
		return r, err
	}
	repos := s.repoList()
	switch len(repos) {
	case 0:
		return nil, errNoneYet
	case 1:
		return repos[0], nil
	}
	return nil, fmt.Errorf("this workspace has %d repositories, so say which with repo (%s)", len(repos), strings.Join(s.names(), ", "))
}

// place is what a path argument means: a repo, a directory to run git in and a
// path from there. An empty rel is all of the repo.
type place struct {
	repo *repository
	git  runner
	rel  string
}

// locate resolves a tool's repo and path arguments. A relative path starts at
// the named repo, or at the workspace's first root without a name, as it does
// for the file tools. The path must be under a root of a repo. With neither
// argument it returns no repo, for the caller to pick.
func (s *Source) locate(name, p string) (place, error) {
	r, err := s.named(name)
	if err != nil {
		return place{}, err
	}
	if p == "" {
		if r == nil {
			return place{}, nil
		}
		return place{repo: r, git: r.git}, nil
	}
	base, repos := s.cfg.Roots[0], s.repoList()
	if r != nil {
		base, repos = r.roots[0], []*repository{r}
	}
	abs := filepath.Clean(p)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(base, p)
	}
	// The deepest root wins, since one root can be a repository inside
	// another.
	var best place
	depth := -1
	for _, r := range repos {
		for _, root := range r.roots {
			if rel, ok := under(root, abs); ok && len(root) > depth {
				best, depth = place{repo: r, git: r.in(root), rel: rel}, len(root)
			}
		}
	}
	if best.repo != nil {
		return best, nil
	}
	for _, root := range s.rootList() {
		if _, ok := under(root, abs); ok && r == nil {
			return place{}, fmt.Errorf("path %q is not in a git repository", p)
		}
	}
	return place{}, fmt.Errorf("path %q is outside the workspace", p)
}

// under is abs from root, or false when it leaves root. Headings show a
// repository's path with its symlinks resolved, so an abs that starts with the
// resolved root counts too.
func under(root, abs string) (string, bool) {
	if rel, err := relPath(root, abs); err == nil {
		return rel, true
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		if rel, err := relPath(real, abs); err == nil {
			return rel, true
		}
	}
	return "", false
}

// section is one repo's part of an answer over several.
type section struct {
	repo *repository
	text string
	err  error // why the repo has no answer, which text says too
}

// join puts each section under a heading when heads is set. With max above 0 it fits them in max bytes. A short section keeps all of its text,
// and the long ones share what is left, so one repo's large diff can't push
// another's out.
func join(secs []section, max int, heads bool) string {
	if len(secs) == 1 && !heads {
		return cut(secs[0].text, max)
	}
	room := make([]int, len(secs))
	if max > 0 {
		order := make([]int, len(secs))
		for i := range order {
			order[i] = i
		}
		slices.SortFunc(order, func(a, b int) int { return len(secs[a].text) - len(secs[b].text) })
		left := max
		for n, i := range order {
			room[i] = min(len(secs[i].text), left/(len(order)-n))
			left -= room[i]
		}
	}
	var b strings.Builder
	for i, s := range secs {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "=== %s (%s)\n", s.repo.name, s.repo.top)
		if max > 0 {
			b.WriteString(cut(s.text, room[i]))
		} else {
			b.WriteString(s.text)
		}
	}
	return b.String()
}
