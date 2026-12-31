package agentsmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func personalExt(t *testing.T, home, root string, change func(*Config)) *Extension {
	t.Helper()
	cfg := Config{Roots: []string{root}, Profile: preset(t, "chakra"), Home: home, Personal: []Personal{
		{Paths: []string{"~/.claude/CLAUDE.md"}, Imports: true, StripComments: true},
		{Paths: []string{"~/.codex/AGENTS.override.md", "~/.codex/AGENTS.md"}},
	}}
	if change != nil {
		change(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPersonalFilesComeFirstInASectionOfTheirOwn(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".claude/CLAUDE.md"), "MY-RULE\n<!-- MY-COMMENT -->\n@more.md")
	write(t, filepath.Join(home, ".claude/more.md"), "MY-IMPORT")
	write(t, filepath.Join(home, ".codex/AGENTS.md"), "CODEX-RULE @more.md")
	write(t, filepath.Join(repo, "AGENTS.md"), "REPO-RULE")

	got := prompt(personalExt(t, home, repo, nil))
	inOrder(t, "prompt", got, "# The user's own instructions", "MY-RULE", "MY-IMPORT", "CODEX-RULE", "# Project instructions", "REPO-RULE")
	if strings.Contains(got, "MY-COMMENT") {
		t.Errorf("the comment wasn't stripped:\n%s", got)
	}
}

func TestAPersonalFileLoadsOnceUnderSeveralNames(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".claude/CLAUDE.md"), "MY-RULE")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.claude/CLAUDE.md", filepath.Join(home, ".codex/AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	// The claude preset reads ~/.claude/CLAUDE.md by itself.
	got := prompt(personalExt(t, home, repo, func(c *Config) { c.Profile = preset(t, "claude") }))
	if n := strings.Count(got, "MY-RULE"); n != 1 {
		t.Errorf("loaded %d times:\n%s", n, got)
	}
}

func TestPersonalFilesShareTheSizeCap(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".claude/CLAUDE.md"), strings.Repeat("m", 60))
	write(t, filepath.Join(repo, "AGENTS.md"), strings.Repeat("r", 60))
	got := prompt(personalExt(t, home, repo, func(c *Config) { c.Profile.MaxBytes = 100 }))
	if m, r := strings.Count(got, "mmmmmmmmmm"), strings.Count(got, "rrrrrrrrrr"); m != 6 || r != 4 {
		t.Errorf("personal %d0 bytes, project %d0 bytes, want 60 and 40:\n%s", m, r, got)
	}
}

func TestAnEditedPersonalFileIsShownAgain(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".claude/CLAUDE.md"), "MY-RULE")
	e := personalExt(t, home, repo, nil)
	prompt(e)
	write(t, filepath.Join(home, ".claude/CLAUDE.md"), "MY-NEW-RULE")
	e.mu.Lock()
	got := e.block()
	e.unlock()
	inOrder(t, "block", got, "your own file", "this version replaces", "MY-NEW-RULE")
}

func TestTheFirstPersonalPathPresentWins(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".codex/AGENTS.md"), "CODEX-RULE")
	write(t, filepath.Join(home, ".codex/AGENTS.override.md"), "CODEX-OVERRIDE")
	got := prompt(personalExt(t, home, repo, nil))
	inOrder(t, "prompt", got, "CODEX-OVERRIDE")
	absent(t, "prompt", got, "CODEX-RULE", "# Project instructions")
}
