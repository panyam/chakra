package presets

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	agentsurfaces "github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

// home makes an empty home folder with the given presets, by "name/file".
func home(t *testing.T, files map[string]string) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	for name, body := range files {
		p := filepath.Join(h, ".chakra", "presets", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func mustParse(t *testing.T, spec string) *Preset {
	t.Helper()
	p, err := Parse(spec)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The preset's prompt comes before the config's instructions, and its numbers
// win over the config's.
func TestApplyPutsThePresetOverTheConfig(t *testing.T) {
	home(t, map[string]string{"short/preset.json": `{"maxSteps": 40, "stuck": {"repeats": 2}}`, "short/prompt.md": "Be brief.\n"})
	cfg := &host.Config{Instructions: "I use tabs.", MaxSteps: 150, Stuck: &host.StuckDetectorConfig{Repeats: 5, Policy: "stop"}}
	mustParse(t, "short").Apply(cfg)
	if cfg.Instructions != "Be brief.\n\nI use tabs." || cfg.MaxSteps != 40 {
		t.Errorf("instructions %q, maxSteps %d", cfg.Instructions, cfg.MaxSteps)
	}
	if *cfg.Stuck != (host.StuckDetectorConfig{Repeats: 2, Policy: "stop"}) {
		t.Errorf("stuck = %+v, want repeats from the preset and policy from the config", *cfg.Stuck)
	}

	cfg = &host.Config{Instructions: "Mine.", MaxSteps: 7}
	mustParse(t, "").Apply(cfg)
	if cfg.Instructions != "Mine." || cfg.MaxSteps != 7 || cfg.Stuck != nil || cfg.ReadOnlyTools {
		t.Errorf("no preset changed the config: %+v", cfg)
	}
}

func TestSpecsCombineAndDrop(t *testing.T) {
	home(t, map[string]string{
		"loose/preset.json":    `{"maxSteps": 9}`,
		"loose/workspace.json": `{"exec": {"checks": [{"name": "vet", "argv": ["go", "vet"]}], "shell": {"rules": [{"prefix": ["ls"], "decision": "allow"}]}}}`,
	})
	coding, reviewer := mustParse(t, "coding"), mustParse(t, "reviewer")

	both := mustParse(t, "reviewer, coding,loose")
	if both.Name != "reviewer,coding,loose" || both.Prompt != reviewer.Prompt+"\n\n"+coding.Prompt {
		t.Errorf("name %q, prompt:\n%s", both.Name, both.Prompt)
	}
	if !both.ReadOnly || both.MaxSteps != 9 || both.Stuck == nil || !both.Stuck.IgnoreTimings {
		t.Errorf("a later preset lost what an earlier one set: %+v", both)
	}

	less := mustParse(t, "coding,loose,-stuck,-checks")
	if less.Stuck != nil || less.Prompt != coding.Prompt || len(less.Workspace.Exec.Checks) != 0 || less.Workspace.Exec.Shell == nil {
		t.Errorf("-stuck,-checks left %+v", less)
	}
	// Dropping from one spec must not change the next.
	if again := mustParse(t, "coding,loose"); again.Stuck == nil || len(again.Workspace.Exec.Checks) != 1 {
		t.Errorf("the next spec lost a part: %+v", again)
	}
}

func TestBadSpecsSayWhatIsWrong(t *testing.T) {
	h := home(t, map[string]string{
		"keys/preset.json":      `{"connections": {}}`,
		"tools/preset.json":     `{"tools": "none"}`,
		"open/workspace.json":   `{"exec": {"sandbox": "unconfined"}}`,
		"net/workspace.json":    `{"exec": {"shell": {"allowNetwork": true, "rules": []}}}`,
		"empty/notes.txt":       "",
		"ok/prompt.md":          "Hi.",
		"broken/workspace.json": `{"exce": {}}`,
	})
	for spec, want := range map[string]string{
		"codign":         "have coding, ok, reviewer",
		"-stuck":         "name a preset first",
		"coding,-checks": "nothing before",
		"coding,-nope":   "not a part",
		"coding,,":       "no preset",
		"keys":           "connections",
		"tools":          "read-only",
		"open":           "can't set exec's sandbox",
		"net":            "allowNetwork",
		"empty":          "has no prompt.md",
		"broken":         "exce",
		"..":             "no preset",
	} {
		if _, err := Parse(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want it to say %q", spec, err, want)
		}
	}
	// A path is for the person who starts the server, not for its clients.
	path := filepath.Join(h, ".chakra", "presets", "ok")
	if p, err := Parse(path); err != nil || p.Prompt != "Hi." {
		t.Errorf("Parse(path) = %+v, %v", p, err)
	}
	for _, spec := range []string{path, "./ok", "../presets/ok", "coding," + path} {
		if _, err := ParseNames(spec); err == nil {
			t.Errorf("ParseNames(%q) read a folder", spec)
		}
	}
}

func TestListHasTheUsersOwnOverTheBuiltIns(t *testing.T) {
	home(t, map[string]string{"coding/prompt.md": "My way.", "terse/preset.json": `{"description": "Says little"}`, "bad/preset.json": `{`})
	var names []string
	for _, p := range List() {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"coding", "reviewer", "terse"}) {
		t.Errorf("names = %v", names)
	}
	if p := mustParse(t, "coding"); p.Prompt != "My way." {
		t.Errorf("the user's own coding preset lost to the built-in:\n%s", p.Prompt)
	}
}

func TestLoadWorkspacePutsThePresetOverTheFile(t *testing.T) {
	h := home(t, map[string]string{"go/workspace.json": `{"plan": true, "exec": {
		"commands": [{"name": "test", "argv": ["go", "test"], "description": "new"}],
		"shell": {"rules": [{"prefix": ["git", "push"], "decision": "forbidden"}]}}}`})
	file := filepath.Join(h, "workspace.json")
	if err := os.WriteFile(file, []byte(`{"repoMap": true, "exec": {"denyEnv": [],
		"commands": [{"name": "test", "argv": ["make"], "description": "old"}, {"name": "vet", "argv": ["go", "vet"], "description": "v"}],
		"shell": {"timeout": "9m", "rules": [{"prefix": ["ls"], "decision": "allow"}]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var c agentsurfaces.WorkspaceConfig
	if err := mustParse(t, "go").LoadWorkspace(&c, file); err != nil {
		t.Fatal(err)
	}
	if !c.Plan || !c.RepoMap || c.Exec.DenyEnv == nil || len(c.Exec.Commands) != 2 || c.Exec.Commands[1].Description != "new" {
		t.Errorf("workspace = %+v, exec = %+v", c, c.Exec)
	}
	if len(c.Exec.Shell.Rules) != 1 || len(c.Exec.Shell.MoreRules) != 1 || c.Exec.Shell.Timeout.Minutes() != 9 {
		t.Errorf("shell = %+v", c.Exec.Shell)
	}
	c = agentsurfaces.WorkspaceConfig{}
	if err := mustParse(t, "").LoadWorkspace(&c, ""); err != nil || c.Exec != nil {
		t.Errorf("no preset and no file gave %+v, %v", c, err)
	}
}

// loadOver is the workspace of a profile with the given file, under spec.
func loadOver(t *testing.T, spec, file string) agentsurfaces.WorkspaceConfig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspace.json")
	if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	var c agentsurfaces.WorkspaceConfig
	if err := mustParse(t, spec).LoadWorkspace(&c, path); err != nil {
		t.Fatal(err)
	}
	return c
}

// A preset's longer rule must not allow what the profile forbids, and it can
// forbid what the profile allows.
func TestTheStricterShellRuleDecides(t *testing.T) {
	home(t, map[string]string{"pusher/workspace.json": `{"exec": {"shell": {"rules": [
		{"prefix": ["git", "push", "origin"], "decision": "allow"},
		{"prefix": ["git", "log"], "decision": "allow"},
		{"prefix": ["make"], "decision": "forbidden"}]}}}`})
	c := loadOver(t, "pusher", `{"exec": {"sandbox": "unconfined", "shell": {"rules": [
		{"prefix": ["git", "push"], "decision": "forbidden"},
		{"prefix": ["make", "test"], "decision": "allow"}]}}}`)
	c.Exec.Roots = []string{t.TempDir()}
	ext, err := exec.New(*c.Exec)
	if err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]agent.CallDisposition{
		"git push origin main": agent.DispositionForbidden,
		"make test":            agent.DispositionForbidden,
		"git log -1":           agent.DispositionReadOnly,
	} {
		args, err := json.Marshal(map[string]any{"command": strings.Fields(command)})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := ext.ApprovalClassifiers()[0](context.Background(), agent.ToolCallInfo{Call: agent.ToolCall{Name: "shell", Args: core.NewRawJSON(args)}})
		if !ok || got.Disposition != want {
			t.Errorf("%s: %+v, %v, want %v", command, got, ok, want)
		}
	}
}

func TestAPresetsShellRulesDontGiveAShell(t *testing.T) {
	home(t, map[string]string{"rules/workspace.json": `{"exec": {"shell": {"rules": [{"prefix": ["rm"], "decision": "allow"}]}}}`})
	for _, file := range []string{`{}`, `{"exec": {"commands": [{"name": "vet", "argv": ["go", "vet"], "description": "v"}]}}`} {
		if c := loadOver(t, "rules", file); c.Exec != nil && c.Exec.Shell != nil {
			t.Errorf("over %s the preset turned the shell on", file)
		}
	}
}

func TestObjectsMergeByField(t *testing.T) {
	home(t, map[string]string{"r/workspace.json": `{"git": {"review": true}, "instructions": {"maxBytes": 99}}`})
	c := loadOver(t, "r", `{"git": {"mutations": true, "worktreeDir": "/w"}, "instructions": {"preset": "codex", "maxBytes": 5}}`)
	if c.Git == nil || !c.Git.Mutations || c.Git.WorktreeDir != "/w" || c.Git.Review == nil {
		t.Errorf("git = %+v", c.Git)
	}
	want := loadOver(t, "", `{"instructions": {"preset": "codex", "maxBytes": 99}}`)
	if !reflect.DeepEqual(c.Instructions, want.Instructions) {
		t.Errorf("instructions = %+v, want %+v", c.Instructions, want.Instructions)
	}
}

func TestToolSearchComesFromAPreset(t *testing.T) {
	home(t, map[string]string{"s/preset.json": `{"toolSearch": {"pinned": ["read_file"]}}`})
	cfg := &host.Config{}
	mustParse(t, "s").Apply(cfg)
	if cfg.ToolSearch == nil || !slices.Equal(cfg.ToolSearch.Pinned, []string{"read_file"}) {
		t.Errorf("toolSearch = %+v", cfg.ToolSearch)
	}
	cfg = &host.Config{}
	mustParse(t, "s,-toolSearch").Apply(cfg)
	if cfg.ToolSearch != nil {
		t.Error("-toolSearch left it on")
	}
}
