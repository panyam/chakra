package surfaces

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
)

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeHome holds every agent's files, with each skill linked from one
// checkout as people set them up.
func fakeHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	putFile(t, filepath.Join(home, ".claude/CLAUDE.md"), "CLAUDE-MINE")
	putFile(t, filepath.Join(home, ".claude/rules/style.md"), "CLAUDE-RULE")
	putFile(t, filepath.Join(home, ".codex/AGENTS.md"), "CODEX-MINE")
	putFile(t, filepath.Join(home, ".copilot/copilot-instructions.md"), "COPILOT-MINE")
	for folder, name := range map[string]string{".claude/skills": "from-claude", ".agents/skills": "from-codex", ".codex/skills": "from-old-codex", ".copilot/skills": "from-copilot", ".cursor/skills": "from-cursor"} {
		putFile(t, filepath.Join(home, "checkout", name, "SKILL.md"), "---\nname: "+name+"\ndescription: d\n---\nbody\n")
		if err := os.MkdirAll(filepath.Join(home, folder), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "checkout", name), filepath.Join(home, folder, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// promptFor runs one turn of the App that agentchat and agentweb would build
// from this workspace file, and returns its system prompt.
func promptFor(t *testing.T, workspaceFile, instructions string) string {
	t.Helper()
	repo := t.TempDir()
	putFile(t, filepath.Join(repo, "AGENTS.md"), "REPO-RULE")
	ws := WorkspaceConfig{Roots: []string{repo}, NoCheckpoint: true}
	if err := ws.LoadFile(writeWorkspaceFile(t, workspaceFile)); err != nil {
		t.Fatal(err)
	}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"})
	app, err := BuildApp(AppSpec{
		Config:       &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test"},
		Workspace:    ws,
		Instructions: instructions,
		Options:      []host.AppOption{host.WithProvider(stub)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	return stub.Requests()[0].Instructions
}

func TestFromReadsAnotherAgentsHome(t *testing.T) {
	fakeHome(t)
	all := []string{"CLAUDE-MINE", "CLAUDE-RULE", "CODEX-MINE", "COPILOT-MINE", "- from-claude:", "- from-codex:", "- from-old-codex:", "- from-copilot:", "- from-cursor:"}
	// ~/.agents/skills is in the default skill folders, so from-codex is
	// always there.
	for _, c := range []struct {
		file, instructions string
		want               []string
	}{
		{`{}`, "", []string{"- from-codex:"}},
		{`{"from": ["claude"]}`, "", []string{"CLAUDE-MINE", "CLAUDE-RULE", "- from-claude:", "- from-codex:"}},
		{`{"from": ["codex"]}`, "", []string{"CODEX-MINE", "- from-codex:", "- from-old-codex:"}},
		{`{"from": ["copilot"]}`, "", []string{"COPILOT-MINE", "- from-copilot:", "- from-codex:"}},
		{`{"from": ["cursor"]}`, "", []string{"- from-cursor:", "- from-codex:"}},
		{`{"from": ["claude", "codex", "copilot", "cursor"]}`, "", all},
		{`{"from": ["claude"], "skills": {"dirs": []}}`, "", []string{"CLAUDE-MINE", "CLAUDE-RULE", "- from-claude:"}},
		{`{"from": ["claude"], "instructions": {"preset": "claude"}}`, "", []string{"CLAUDE-MINE", "CLAUDE-RULE", "- from-claude:", "- from-codex:"}},
		{`{"from": ["claude"]}`, "codex", []string{"CLAUDE-MINE", "CLAUDE-RULE", "CODEX-MINE", "- from-claude:", "- from-codex:"}},
		{`{"from": ["claude"]}`, "off", []string{"- from-claude:", "- from-codex:"}},
	} {
		got := promptFor(t, c.file, c.instructions)
		want := map[string]int{}
		for _, w := range c.want {
			want[w] = 1
		}
		for _, w := range all {
			if n := strings.Count(got, w); n != want[w] {
				t.Errorf("%s --instructions=%q: %q appears %d times, want %d", c.file, c.instructions, w, n, want[w])
			}
		}
		if repo := strings.Contains(got, "REPO-RULE"); repo == (c.instructions == "off") {
			t.Errorf("%s --instructions=%q: the repository's file in the prompt = %v", c.file, c.instructions, repo)
		}
		if mine := strings.Index(got, "CLAUDE-MINE"); mine > strings.Index(got, "REPO-RULE") && c.instructions != "off" {
			t.Errorf("%s: the user's file comes after the repository's", c.file)
		}
	}
}

func TestFromRefusesAnUnknownAgent(t *testing.T) {
	var ws WorkspaceConfig
	if err := ws.LoadFile(writeWorkspaceFile(t, `{"from": ["cluade"]}`)); err == nil || !strings.Contains(err.Error(), "claude codex copilot cursor") {
		t.Errorf("err = %v, want one that lists the agents", err)
	}
	ws = WorkspaceConfig{Roots: []string{t.TempDir()}, From: []string{"cluade"}}
	if _, err := WorkspaceExtensions(ws); err == nil {
		t.Error("WorkspaceExtensions took an unknown agent")
	}
	if _, err := WorkspaceSkillDirs(ws); err == nil {
		t.Error("WorkspaceSkillDirs took an unknown agent")
	}
}
