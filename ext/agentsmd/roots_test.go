package agentsmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra/host"
)

var _ host.RootAdder = (*Extension)(nil)

func addRoot(t *testing.T, e *Extension, dir string) {
	t.Helper()
	if err := e.AddRoot(dir); err != nil {
		t.Fatal(err)
	}
}

func TestAnAddedRootsInstructionsReachTheNextCall(t *testing.T) {
	main := tree(t, map[string]string{".git/": "", "AGENTS.md": "main rule"})
	sib := tree(t, map[string]string{".git/": "", "AGENTS.md": "sibling rule", "sub/AGENTS.md": "sub rule"})
	e := newExt(t, preset(t, "chakra"), "", main)
	before := prompt(e)
	absent(t, "block", block(t, e), "sibling rule")

	addRoot(t, e, sib)
	inOrder(t, "block", block(t, e), filepath.Join(sib, "AGENTS.md"), "applies within "+sib, "sibling rule")
	absent(t, "block", block(t, e), "main rule", "sub rule")
	if prompt(e) != before {
		t.Error("the system prompt changed mid-session")
	}

	call(t, e, map[string]any{"path": filepath.Join(sib, "sub", "x.go")})
	got := block(t, e)
	inOrder(t, "block", got, "sibling rule", "sub rule")
	if strings.Count(got, "sibling rule") != 1 {
		t.Errorf("the sibling's file shows twice:\n%s", got)
	}

	write(t, filepath.Join(sib, "AGENTS.md"), "sibling rule two")
	inOrder(t, "block after an edit", block(t, e), "sibling rule two")

	if err := e.RemoveRoot(sib); err != nil {
		t.Fatal(err)
	}
	absent(t, "block after RemoveRoot", block(t, e), "sibling rule", "sub rule")
}

func TestARootAddedBeforeTheFirstTurnJoinsThePrompt(t *testing.T) {
	main := tree(t, map[string]string{".git/": "", "AGENTS.md": "main rule"})
	sib := tree(t, map[string]string{".git/": "", "AGENTS.md": "sibling rule"})
	e := newExt(t, preset(t, "chakra"), "", main)
	addRoot(t, e, sib)
	inOrder(t, "prompt", prompt(e), "main rule", "sibling rule")
	absent(t, "block", block(t, e), "sibling rule")
}

func TestAPrimaryOnlyProfileReadsNoStartupFilesForAnAddedRoot(t *testing.T) {
	main := tree(t, map[string]string{".git/": "", "CLAUDE.md": "main rule"})
	sib := tree(t, map[string]string{".git/": "", "CLAUDE.md": "sibling rule", "sub/CLAUDE.md": "sub rule"})
	e := newExt(t, preset(t, "claude"), "", main)
	prompt(e)
	addRoot(t, e, sib)
	absent(t, "block", block(t, e), "sibling rule")
	call(t, e, map[string]any{"path": filepath.Join(sib, "sub", "x.go")})
	inOrder(t, "block", block(t, e), "sub rule")
}

func TestAFrozenProfileKeepsAnAddedRootsFilesAsFirstRead(t *testing.T) {
	p := preset(t, "chakra")
	p.Changes, p.Subdirs = ChangesFreeze, SubdirsOff
	p.Rules = []string{".rules"}
	main := tree(t, map[string]string{".git/": "", "AGENTS.md": "main rule"})
	sib := tree(t, map[string]string{".git/": "", "AGENTS.md": "sibling rule", ".rules/a.md": "always do this"})
	e := newExt(t, p, "", main)
	prompt(e)
	addRoot(t, e, sib)
	write(t, filepath.Join(sib, "AGENTS.md"), "changed text")
	got := block(t, e)
	inOrder(t, "block", got, "sibling rule", "always do this")
	absent(t, "block", got, "changed text")
}

func TestAddedRootsAnnounceOnceAndConfiguredOnesStay(t *testing.T) {
	main := tree(t, map[string]string{".git/": "", "AGENTS.md": "main rule"})
	sib := tree(t, map[string]string{".git/": "", "AGENTS.md": "sibling rule"})
	e := newExt(t, preset(t, "chakra"), "", main)
	var said []string
	e.SetAnnounce(func(s string) { said = append(said, s) })
	prompt(e)
	said = nil
	addRoot(t, e, sib)
	addRoot(t, e, sib)
	block(t, e)
	if len(said) != 1 || !strings.Contains(said[0], filepath.Join(sib, "AGENTS.md")) {
		t.Errorf("announced %q, want one line with the sibling's file", said)
	}
	said = nil
	if err := e.RemoveRoot(sib); err != nil {
		t.Fatal(err)
	}
	block(t, e)
	if len(said) != 0 {
		t.Errorf("removing a folder announced %q", said)
	}
	if err := e.RemoveRoot(main); err == nil {
		t.Error("a configured root was removed")
	}
	if err := e.RemoveRoot(os.TempDir()); err != nil {
		t.Errorf("a directory that isn't a root: %v", err)
	}
}
