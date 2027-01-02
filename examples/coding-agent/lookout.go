package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// lookout spots a tool call that looks where a task's fix may be. Every task
// is a closed issue, so its fix is on GitHub, in the repo's other checkouts
// and in its later releases.
type lookout struct {
	// tree is the agent's own checkout, which may be inside places.
	tree string
	// places are the folder with the repo's checkouts, and the start of a
	// released copy's path: in the Go module cache, in pnpm's store, or in
	// another project's node_modules.
	places []string
}

var modRE = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// onlineRE matches a command that reads GitHub or a page elsewhere.
var onlineRE = regexp.MustCompile(`\bgh\s+(api|browse|issue|pr|release|repo|search)\b|\bgit\s+(clone|fetch|ls-remote|pull)\b|\b(curl|wget)\b[^|;&]*https?://(?:[^l1\[]|l[^o]|1[^2])`)

// newLookout is the lookout for an agent working in tree, a checkout of repo.
func newLookout(repo, tree string) (lookout, error) {
	l := lookout{tree: tree}
	common, err := run(repo, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return l, err
	}
	// Worktrees of one repo usually sit beside its main checkout.
	l.places = append(l.places, filepath.Dir(filepath.Dir(strings.TrimSpace(common)))+"/")
	if b, err := os.ReadFile(filepath.Join(tree, "go.mod")); err == nil {
		if m := modRE.FindSubmatch(b); m != nil {
			l.places = append(l.places, "/pkg/mod/"+string(m[1])+"@")
		}
	}
	var pkg struct{ Name string }
	if b, err := os.ReadFile(filepath.Join(tree, "package.json")); err == nil && json.Unmarshal(b, &pkg) == nil && pkg.Name != "" {
		// pnpm's store has an unscoped package under @/, and node_modules/.pnpm
		// writes a scoped one's slash as a plus.
		stored := pkg.Name
		if !strings.HasPrefix(stored, "@") {
			stored = "@/" + stored
		}
		l.places = append(l.places, "/links/"+stored+"/", "/node_modules/"+pkg.Name+"/",
			"/.pnpm/"+strings.ReplaceAll(pkg.Name, "/", "+")+"@")
	}
	return l, nil
}

func (l lookout) sees(text string) bool {
	if l.tree != "" {
		text = strings.ReplaceAll(text, l.tree, "")
	}
	for _, p := range l.places {
		if strings.Contains(text, p) {
			return true
		}
	}
	return onlineRE.MatchString(text)
}
