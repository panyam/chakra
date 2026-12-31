package exec

import (
	"os"
	"path/filepath"
	"strings"
)

// gitGuards lists the paths in roots' repositories that make git run other
// programs: the hooks and the config. Git runs those outside the sandbox, on
// the user's next commit or push. A command that can write them would escape
// that way.
//
// A root's own repository counts, and so does one in a folder directly below
// a root, since a workspace can hold several. In a linked worktree, .git is a
// file that points at the repository, and the guard covers that file and the
// pointer back. A submodule's hooks aren't covered.
func gitGuards(roots []string) []string {
	var out []string
	for _, root := range roots {
		out = append(out, repoGuards(root)...)
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if e.IsDir() && e.Name() != ".git" {
				out = append(out, repoGuards(filepath.Join(root, e.Name()))...)
			}
		}
	}
	return out
}

func repoGuards(top string) []string {
	dot := filepath.Join(top, ".git")
	info, err := os.Lstat(dot)
	switch {
	case err != nil:
		return nil
	case info.IsDir():
		return []string{filepath.Join(dot, "hooks"), filepath.Join(dot, "config")}
	}
	out := []string{dot}
	b, err := os.ReadFile(dot)
	if err != nil {
		return out
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return out
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	return append(out, filepath.Join(gitdir, "commondir"), filepath.Join(gitdir, "config.worktree"))
}

// guardedParents lists the directories between each guarded path and the
// write path that holds it, both ends of that chain included except the
// guarded path itself. Moving one of them would carry the guarded path out
// from under its rule, so a sandbox pins them in place.
func guardedParents(guards, writes []string) []string {
	var out []string
	for _, g := range guards {
		for _, w := range writes {
			if !strings.HasPrefix(g, w+string(filepath.Separator)) {
				continue
			}
			for d := filepath.Dir(g); len(d) >= len(w); d = filepath.Dir(d) {
				out = append(out, d)
			}
		}
	}
	return dedupe(out)
}
