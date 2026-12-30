package git

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// TurnDiff records what a turn changed in the workspace. It is the difference
// between a snapshot taken when the turn started and one taken when it ended.
// It counts every file git would see, whichever tool or command wrote it.
// Untracked files are included and ignored ones are left out.
type TurnDiff struct {
	// Repos has one entry for each repository the turn changed, in the order
	// of Config.Roots. It is empty when the turn changed nothing.
	Repos []RepoDiff
	// Stat is git's per-file summary, and Patch the unified diff. In a
	// workspace with several repositories, each one it changed has a heading
	// in both. Both are empty when the turn changed nothing.
	Stat, Patch string
	// Files, Added and Deleted count the changed files and lines, over every
	// repository.
	Files, Added, Deleted int
}

// RepoDiff is what a turn changed in one repository.
type RepoDiff struct {
	// Name is what a tool's repo argument calls the repository, and Top is
	// the top directory of its work tree.
	Name, Top string
	// Before and After are the snapshots' git tree ids, so a caller can ask
	// git for more (git diff Before After -- path).
	Before, After string
	Stat, Patch   string

	Files, Added, Deleted int
}

// Empty reports whether the turn changed nothing.
func (d TurnDiff) Empty() bool { return len(d.Repos) == 0 }

// Summary is the one line the extension announces, such as "this turn
// changed 3 files (+12 -4)".
func (d TurnDiff) Summary() string {
	if d.Empty() {
		return "this turn changed no files"
	}
	noun := "files"
	if d.Files == 1 {
		noun = "file"
	}
	where := ""
	if n := len(d.Repos); n > 1 {
		where = fmt.Sprintf(" in %d repositories", n)
	}
	return fmt.Sprintf("this turn changed %d %s%s (+%d -%d)", d.Files, noun, where, d.Added, d.Deleted)
}

// snapshots records every repo at once, so a workspace with several takes as
// long as its slowest. A repo that can't be recorded is left out, and then the
// turn's diff doesn't cover it. The keys are the tops of the work trees.
func (s *Source) snapshots(ctx context.Context) map[string]string {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string]string{}
	for _, r := range s.repoList() {
		wg.Go(func() {
			tree, err := r.snapshot(ctx)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out[r.top] = tree
		})
	}
	wg.Wait()
	return out
}

// since reports what changed between two sets of snapshots.
func (s *Source) since(ctx context.Context, before, after map[string]string) TurnDiff {
	repos := s.repoList()
	var d TurnDiff
	var stats, patches []section
	for _, r := range repos {
		b, a := before[r.top], after[r.top]
		if b == "" || a == "" {
			continue
		}
		rd, err := r.diffTrees(ctx, b, a)
		if err != nil || rd.Files == 0 {
			continue
		}
		d.Repos = append(d.Repos, rd)
		d.Files, d.Added, d.Deleted = d.Files+rd.Files, d.Added+rd.Added, d.Deleted+rd.Deleted
		stats = append(stats, section{repo: r, text: rd.Stat})
		patches = append(patches, section{repo: r, text: rd.Patch})
	}
	if !d.Empty() {
		heads := len(repos) > 1
		d.Stat, d.Patch = join(stats, 0, heads), join(patches, 0, heads)
	}
	return d
}

// snapshot records the repo as a git tree without touching the user's
// index or files. It copies the real index to a scratch file, so git only
// rehashes files whose stat changed. It stages everything into the copy and
// writes the copy as a tree. The blobs go into the repository's object store
// unreferenced, and git's own gc removes them in time.
func (r *repository) snapshot(ctx context.Context) (string, error) {
	tmp, err := os.CreateTemp("", "chakra-git-index-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	var stamp time.Time
	if real, err := r.git.run(ctx, nil, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		if f, err := os.Open(strings.TrimSpace(real)); err == nil {
			_, err = io.Copy(tmp, f)
			if fi, serr := f.Stat(); serr == nil {
				stamp = fi.ModTime()
			}
			f.Close()
			if err != nil {
				tmp.Close()
				return "", err
			}
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if !stamp.IsZero() {
		// git rereads a file whose time isn't older than its index's, since an
		// edit in the same second can keep the size. A copy with a newer time
		// would turn that check off.
		if err := os.Chtimes(tmpName, stamp, stamp); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + tmpName}
	if fi, _ := os.Stat(tmpName); fi.Size() == 0 {
		os.Remove(tmpName) // git refuses an empty file as an index; none at all is a fresh one
	}
	whole := r.in(r.top)
	if _, err := whole.run(ctx, env, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := whole.run(ctx, env, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(tree), nil
}

// diffTrees reports what changed from one snapshot to the next, under the
// repo's roots.
func (r *repository) diffTrees(ctx context.Context, before, after string) (RepoDiff, error) {
	d := RepoDiff{Name: r.name, Top: r.top, Before: before, After: after}
	if before == after {
		return d, nil
	}
	git := r.in(r.top)
	diff := func(args ...string) (string, error) {
		args = append([]string{"diff", "--no-ext-diff", "--no-textconv"}, args...)
		return git.run(ctx, nil, append(append(args, before, after, "--"), r.scope()...)...)
	}
	var err error
	if d.Stat, err = diff("--stat"); err != nil {
		return d, err
	}
	if d.Patch, err = diff(); err != nil {
		return d, err
	}
	nums, err := diff("--numstat")
	if err != nil {
		return d, err
	}
	for _, l := range strings.Split(strings.TrimSpace(nums), "\n") {
		var a, del int
		var path string
		if l == "" {
			continue
		}
		d.Files++
		if n, _ := fmt.Sscanf(l, "%d\t%d\t%s", &a, &del, &path); n == 3 {
			d.Added += a
			d.Deleted += del
		}
	}
	return d, nil
}
