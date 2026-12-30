package git

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// DefaultMaxOutput caps a tool's text when Config.MaxOutput is 0.
const DefaultMaxOutput = 64 << 10

// Config configures the git tools.
type Config struct {
	// Roots are the workspace directories, and every path a tool takes is
	// confined to them. At least one must be inside a git work tree, or New
	// returns ErrNoRepository. One that is in none is left out. With roots in
	// several repositories, the reads cover all of them, and every tool takes
	// a repo argument to name one. A relative path starts at the first root.
	// AddRoot adds more later.
	Roots []string

	// AllowNone accepts Roots with no repository, for a workspace that may get
	// one later, by git init or AddRoot. The source offers no tools until then.
	AllowNone bool

	// Mutations offers git_commit and git_branch. Off by default, so a
	// workspace gets read-only git unless the wiring asks for more.
	Mutations bool

	// WorktreeDir offers git_worktree_add and git_worktree_remove when set.
	// Those tools create and remove worktrees as directories directly under
	// it, and the call names each one. It's kept apart from Roots, so a
	// worktree is never created inside the tree it came from.
	WorktreeDir string

	// MaxOutput caps each tool's text in bytes, DefaultMaxOutput when 0. A
	// longer output is cut with a note saying how much was left out.
	MaxOutput int

	// Review offers the review tool and the /review command (#152) when set.
	// They need a host that lends sub-agents a provider (host.SubAgentUser).
	// It is off by default, since a review spends model calls.
	Review *ReviewConfig
}

// Source is the git tool set over one workspace, an agent.ToolSource.
type Source struct {
	bin string
	cfg Config    // Roots is the starting set; rootList has the current one
	rev *reviewer // nil unless Config.Review is set

	finding sync.Mutex // held while looking for repositories
	changed func()     // set before any turn; see look

	mu    sync.RWMutex
	roots []string
	repos []*repository // replaced as a whole, never changed in place
	// found has a snapshot of each repository that appeared since the last
	// startTurn, by the top of its work tree. A turn's diff starts there.
	found map[string]string
}

// NewSource checks that git is on PATH and that one of Roots is inside a git
// work tree, and returns the tools Config asks for.
func NewSource(cfg Config) (*Source, error) {
	if len(cfg.Roots) == 0 || slices.Contains(cfg.Roots, "") {
		return nil, fmt.Errorf("git: Config.Roots needs at least one directory, and no empty one")
	}
	roots := make([]string, len(cfg.Roots))
	for i, r := range cfg.Roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, err
		}
		roots[i] = abs
	}
	cfg.Roots = roots
	bin, err := lookGit()
	if err != nil {
		return nil, err
	}
	if cfg.MaxOutput <= 0 {
		cfg.MaxOutput = DefaultMaxOutput
	}
	repos, err := findRepos(context.Background(), bin, roots)
	if err != nil && !(cfg.AllowNone && errors.Is(err, ErrNoRepository)) {
		return nil, err
	}
	if cfg.WorktreeDir != "" {
		if cfg.WorktreeDir, err = filepath.Abs(cfg.WorktreeDir); err != nil {
			return nil, err
		}
	}
	s := &Source{bin: bin, cfg: cfg, roots: roots, repos: repos}
	if cfg.Review != nil {
		s.rev = &reviewer{src: s, cfg: *cfg.Review}
	}
	return s, nil
}

func (s *Source) defs() []core.ToolDef {
	defs := readDefs()
	if s.cfg.Mutations {
		defs = append(defs, mutationDefs()...)
	}
	if s.cfg.WorktreeDir != "" {
		defs = append(defs, worktreeDefs()...)
	}
	if s.rev != nil {
		defs = append(defs, reviewDef())
	}
	return defs
}

// Tools lists the tools Config enabled. The reads are always there, and the
// mutation and worktree tools only when asked for. The host lists tools before
// each step, so this is also where a repository made in the last step is
// noticed. With no repository there are no tools.
func (s *Source) Tools(ctx context.Context) ([]core.ToolDef, error) {
	s.refresh(ctx)
	repos := s.repoList()
	if len(repos) == 0 {
		return nil, nil
	}
	defs := s.defs()
	if len(repos) > 1 {
		for i := range defs {
			defs[i] = withRepo(defs[i], repos)
		}
	}
	return defs, nil
}

// Call runs one tool. A git failure, such as an unknown ref or nothing to
// commit, comes back as an IsError result for the model to act on. Call
// returns an error only for a tool this source doesn't offer.
func (s *Source) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if !s.offers(name) {
		return nil, fmt.Errorf("git: unknown tool %q", name)
	}
	if name == "review" {
		return s.rev.call(ctx, args), nil
	}
	var out []section
	var err error
	switch name {
	case "git_status":
		out, err = s.status(ctx, args)
	case "git_diff":
		out, err = s.diff(ctx, args)
	case "git_log":
		out, err = s.log(ctx, args)
	case "git_commit":
		out, err = s.mutate(args, func(r *repository) (string, error) { return s.commit(ctx, r, args) })
	case "git_branch":
		out, err = s.mutate(args, func(r *repository) (string, error) { return s.branch(ctx, r, args) })
	case "git_worktree_add":
		out, err = s.mutate(args, func(r *repository) (string, error) { return s.worktreeAdd(ctx, r, args) })
	case "git_worktree_remove":
		out, err = s.mutate(args, func(r *repository) (string, error) { return s.worktreeRemove(ctx, r, args) })
	}
	if err != nil {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: err.Error()}}, IsError: true}, nil
	}
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: join(out, s.cfg.MaxOutput, len(out) > 1)}}}, nil
}

func (s *Source) offers(name string) bool {
	for _, d := range s.defs() {
		if d.Name == name {
			return true
		}
	}
	return false
}

// each runs fn on every repo. A repo it fails on says so in its section, and
// only a failure on all of them is an error.
func each(repos []*repository, fn func(*repository) (string, error)) ([]section, error) {
	if len(repos) == 0 {
		return nil, errNoneYet
	}
	var secs []section
	var first error
	failed := 0
	for _, r := range repos {
		out, err := fn(r)
		if err != nil {
			if first == nil {
				first = err
			}
			failed++
			out = err.Error() + "\n"
		}
		secs = append(secs, section{repo: r, text: out, err: err})
	}
	if failed == len(repos) {
		return nil, first
	}
	return secs, nil
}

func (s *Source) status(ctx context.Context, args map[string]any) ([]section, error) {
	name, _ := args["repo"].(string)
	r, err := s.named(name)
	if err != nil {
		return nil, err
	}
	repos := s.repoList()
	if r != nil {
		repos = []*repository{r}
	}
	return each(repos, func(r *repository) (string, error) {
		out, err := r.git.run(ctx, nil, "status", "--porcelain=v1", "--branch", "--untracked-files=all")
		if err != nil {
			return "", err
		}
		if strings.Count(out, "\n") <= 1 {
			out += "(clean: nothing changed, nothing untracked)\n"
		}
		return out, nil
	})
}

func (s *Source) diff(ctx context.Context, args map[string]any) ([]section, error) {
	base, _ := args["base"].(string)
	commit, _ := args["commit"].(string)
	stat, _ := args["stat"].(bool)
	p, _ := args["path"].(string)
	name, _ := args["repo"].(string)
	return s.diffs(ctx, DiffTarget{Repo: name, Base: base, Commit: commit, Path: p, Stat: stat})
}

// DiffTarget says which changes Diff reports. With neither Base nor Commit
// set, it's the uncommitted ones.
type DiffTarget struct {
	// Repo names one repository of the workspace. Empty means all of them, or
	// the one Path is in. With several repositories, a Commit needs Repo or
	// Path.
	Repo string
	// Base diffs the working tree against the merge base of HEAD and this
	// branch or commit. So only this branch's changes show. If Base gained
	// commits since then, they don't show.
	Base string
	// Commit is that one commit's change.
	Commit string
	// Path narrows the diff to a file or directory under one of the roots.
	Path string
	// Stat reports files and line counts instead of the patch.
	Stat bool
}

// noChanges is a diff's text when there are none.
const noChanges = "(no changes)\n"

// Diff returns the changes that t names, as git prints them. After an
// uncommitted diff it lists untracked files, since git diff leaves them out.
// With several repositories each has its own heading. The text matches
// git_diff's answer, uncapped.
func (s *Source) Diff(ctx context.Context, t DiffTarget) (string, error) {
	secs, err := s.diffs(ctx, t)
	if err != nil {
		return "", err
	}
	return join(secs, 0, len(secs) > 1), nil
}

func (s *Source) diffs(ctx context.Context, t DiffTarget) ([]section, error) {
	if t.Base != "" && t.Commit != "" {
		return nil, fmt.Errorf("give base or commit, not both")
	}
	if t.Commit != "" {
		if err := checkRef("commit", t.Commit); err != nil {
			return nil, err
		}
	}
	if t.Base != "" {
		if err := checkRef("base", t.Base); err != nil {
			return nil, err
		}
	}
	at, err := s.locate(t.Repo, t.Path)
	if err != nil {
		return nil, err
	}
	if at.repo == nil && t.Commit != "" {
		// A commit is in one repository, and HEAD means another in each.
		if at.repo, err = s.one(""); err != nil {
			return nil, err
		}
		at.git = at.repo.git
	}
	if at.repo != nil {
		out, err := s.diffIn(ctx, at, t)
		if err != nil {
			return nil, err
		}
		return []section{{repo: at.repo, text: out}}, nil
	}
	return each(s.repoList(), func(r *repository) (string, error) {
		return s.diffIn(ctx, place{repo: r, git: r.git}, t)
	})
}

// diffIn is t's diff in one place, whatever t's Repo and Path say.
func (s *Source) diffIn(ctx context.Context, at place, t DiffTarget) (string, error) {
	args := []string{"diff", "--no-ext-diff", "--no-textconv"}
	switch {
	case t.Commit != "":
		args = []string{"show", "--no-ext-diff", "--no-textconv", "--format=commit %H%nAuthor: %an <%ae>%nDate:   %ad%n%n%w(0,4,4)%B"}
		if t.Stat {
			args = append(args, "--stat")
		}
		args = append(args, t.Commit)
	case t.Base != "":
		mb, err := at.git.run(ctx, nil, "merge-base", t.Base, "HEAD")
		if err != nil {
			return "", err
		}
		if t.Stat {
			args = append(args, "--stat")
		}
		args = append(args, strings.TrimSpace(mb))
	default:
		if t.Stat {
			args = append(args, "--stat")
		}
		args = append(args, at.git.head(ctx))
	}
	if at.rel != "" {
		args = append(args, "--", at.rel)
	}
	out, err := at.git.run(ctx, nil, args...)
	if err != nil {
		return "", err
	}
	if t.Commit == "" && t.Base == "" {
		untracked, err := untracked(ctx, at)
		if err != nil {
			return "", err
		}
		if untracked != "" {
			out += "\nuntracked (not in the diff above):\n" + untracked
		}
	}
	if out == "" {
		out = noChanges
	}
	return out, nil
}

// head is HEAD, or the empty tree in a repository with no commits yet.
func (r runner) head(ctx context.Context) string {
	if _, err := r.run(ctx, nil, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return emptyTree
	}
	return "HEAD"
}

// untracked lists at's untracked files, one per line. git lists only those
// under the directory it runs in, so a repo with several roots is listed from
// its top.
func untracked(ctx context.Context, at place) (string, error) {
	args, git := []string{"ls-files", "--others", "--exclude-standard"}, at.git
	switch {
	case at.rel != "":
		args = append(args, "--", at.rel)
	case len(at.repo.roots) > 1:
		git = at.repo.in(at.repo.top)
		args = append(append(args, "--"), at.repo.scope()...)
	}
	out, err := git.run(ctx, nil, args...)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			b.WriteString("  " + l + "\n")
		}
	}
	return b.String(), nil
}

func (s *Source) log(ctx context.Context, args map[string]any) ([]section, error) {
	n := 20
	if v, ok := args["limit"].(float64); ok && v >= 1 {
		n = min(int(v), 200)
	}
	p, _ := args["path"].(string)
	name, _ := args["repo"].(string)
	at, err := s.locate(name, p)
	if err != nil {
		return nil, err
	}
	if at.repo == nil {
		if at.repo, err = s.one(""); err != nil {
			return nil, err
		}
		at.git = at.repo.git
	}
	if at.git.head(ctx) == emptyTree {
		return only(at.repo, "(no commits yet)\n", nil)
	}
	a := []string{"log", "--date=short", "--format=%h %ad %an  %s", fmt.Sprintf("-n%d", n)}
	if at.rel != "" {
		a = append(a, "--", at.rel)
	}
	out, err := at.git.run(ctx, nil, a...)
	return only(at.repo, out, err)
}

// only is the answer of a tool that works on one repo.
func only(r *repository, out string, err error) ([]section, error) {
	if err != nil {
		return nil, err
	}
	return []section{{repo: r, text: out}}, nil
}

// mutate runs fn, a tool that changes one repo, on the repo args names.
func (s *Source) mutate(args map[string]any, fn func(*repository) (string, error)) ([]section, error) {
	name, _ := args["repo"].(string)
	r, err := s.one(name)
	if err != nil {
		return nil, err
	}
	out, err := fn(r)
	return only(r, out, err)
}

func (s *Source) commit(ctx context.Context, r *repository, args map[string]any) (string, error) {
	msg, _ := args["message"].(string)
	if strings.TrimSpace(msg) == "" {
		return "", fmt.Errorf("a commit needs a message")
	}
	if all, _ := args["all"].(bool); all {
		if _, err := r.git.run(ctx, nil, "add", "-A"); err != nil {
			return "", err
		}
	}
	if _, err := r.git.run(ctx, nil, "commit", "-m", msg); err != nil {
		return "", err
	}
	return r.git.run(ctx, nil, "log", "-1", "--format=committed %h %s", "--stat")
}

func (s *Source) branch(ctx context.Context, r *repository, args map[string]any) (string, error) {
	name, _ := args["name"].(string)
	if _, err := r.git.run(ctx, nil, "check-ref-format", "--branch", name); err != nil || strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("%q is not a branch name git accepts", name)
	}
	if _, err := r.git.run(ctx, nil, "switch", "-c", name); err != nil {
		return "", err
	}
	return fmt.Sprintf("created branch %s from HEAD and switched to it\n", name), nil
}

func (s *Source) worktreePath(args map[string]any) (string, string, error) {
	name, _ := args["name"].(string)
	if !namePattern.MatchString(name) {
		return "", "", fmt.Errorf("worktree name %q: use letters, digits, '.', '_' or '-'", name)
	}
	return name, filepath.Join(s.cfg.WorktreeDir, name), nil
}

func (s *Source) worktreeAdd(ctx context.Context, r *repository, args map[string]any) (string, error) {
	name, dir, err := s.worktreePath(args)
	if err != nil {
		return "", err
	}
	branch, _ := args["branch"].(string)
	if branch == "" {
		branch = name
	}
	if _, err := r.git.run(ctx, nil, "check-ref-format", "--branch", branch); err != nil || strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("%q is not a branch name git accepts", branch)
	}
	if _, err := r.git.run(ctx, nil, "worktree", "add", "-b", branch, dir, "HEAD"); err != nil {
		return "", err
	}
	return fmt.Sprintf("created worktree %s on new branch %s, from HEAD\n", dir, branch), nil
}

func (s *Source) worktreeRemove(ctx context.Context, r *repository, args map[string]any) (string, error) {
	_, dir, err := s.worktreePath(args)
	if err != nil {
		return "", err
	}
	a := []string{"worktree", "remove"}
	if force, _ := args["force"].(bool); force {
		a = append(a, "--force")
	}
	if _, err := r.git.run(ctx, nil, append(a, dir)...); err != nil {
		return "", err
	}
	return fmt.Sprintf("removed worktree %s (its branch is kept)\n", dir), nil
}
