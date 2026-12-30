package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DataDirs lists the directories outside roots that git writes to when it
// commits in one of them. A linked worktree keeps its commits and branches in
// the original repository, and so does a root that is a folder inside its
// repository. A sandbox that confines writes to roots has to allow these too,
// or every commit there fails.
//
// It leaves out the repository's hooks and config. Git runs both outside the
// sandbox, on the user's next command. Roots outside git add nothing, and
// neither does any root when git isn't on PATH.
func DataDirs(ctx context.Context, roots ...string) []string {
	bin, err := lookGit()
	if err != nil {
		return nil
	}
	var out []string
	for _, root := range roots {
		dir, err := runner{bin: bin, root: root}.run(ctx, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			continue
		}
		common := strings.TrimSpace(dir)
		if slices.ContainsFunc(roots, func(r string) bool { _, in := under(r, common); return in }) {
			continue
		}
		for _, name := range []string{"objects", "refs", "logs", "worktrees"} {
			d := filepath.Join(common, name)
			if info, err := os.Stat(d); err == nil && info.IsDir() && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}
