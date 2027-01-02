package surfaces

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
)

// A read-only workspace offers no tool that can change anything, however much
// the workspace file turns on.
func TestReadOnlyWorkspace(t *testing.T) {
	ws := t.TempDir()
	if out, err := exec.Command("git", "-C", ws, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	build := func(readOnly string) (map[string]bool, string) {
		cfg := WorkspaceConfig{Roots: []string{ws}, CheckpointStore: t.TempDir()}
		err := cfg.LoadFile(writeWorkspaceFile(t, `{`+readOnly+`
			"git": {"mutations": true, "worktreeDir": "`+strings.ReplaceAll(t.TempDir(), `\`, `\\`)+`"},
			"practices": [{"name": "tests", "kind": "command_passes", "with": {"command": "test"}, "onFail": "continue"}],
			"exec": {"sandbox": "unconfined",
				"shell": {"rules": [], "processes": true},
				"checks": [{"name": "vet", "argv": ["go", "vet", "{dir}"], "extensions": [".go"]}],
				"checkSwitch": true,
				"commands": [
					{"name": "test", "argv": ["go", "version"], "description": "tests"},
					{"name": "look", "argv": ["go", "version"], "description": "looks", "readOnly": true}]}}`))
		if err != nil {
			t.Fatal(err)
		}
		stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})
		app, err := BuildApp(AppSpec{Config: &host.Config{}, Workspace: cfg, Options: []host.AppOption{host.WithProvider(stub)}})
		if err != nil {
			t.Fatal(err)
		}
		defer app.Close()
		if err := app.RunTurn(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		offered := map[string]bool{}
		req := stub.Requests()[0]
		for _, d := range req.Tools {
			ro, _ := d.Annotations["readOnlyHint"].(bool)
			offered[d.Name] = ro
		}
		return offered, req.Instructions
	}

	all, _ := build("")
	for _, name := range []string{"write_file", "edit_file", "shell", "exec_command", "run_test", "git_commit", "git_worktree_add", "set_checks"} {
		if _, ok := all[name]; !ok {
			t.Errorf("without readOnly, %s is missing from %v", name, all)
		}
	}
	got, prompt := build(`"readOnly": true,`)
	// Neither of these changes a file, and neither has the mark.
	unmarked := map[string]bool{"load_skill": true, "add_folder": true}
	for name, ro := range got {
		if !ro && !unmarked[name] {
			t.Errorf("%s is offered, and it isn't marked read-only", name)
		}
	}
	for _, name := range []string{"read_file", "search_files", "run_look", "git_diff"} {
		if !got[name] {
			t.Errorf("%s is missing from %v", name, got)
		}
	}
	if strings.Contains(prompt, "expect_hash") || strings.Contains(prompt, "shell") {
		t.Errorf("the prompt describes tools it doesn't have:\n%s", prompt)
	}
}

// Without git in the workspace file, a read-only workspace still has the git
// tools that read.
func TestReadOnlyTurnsOnGit(t *testing.T) {
	c := WorkspaceConfig{ReadOnly: true}.readOnly()
	if c.Git == nil || c.Git.Mutations || c.Exec != nil {
		t.Errorf("git = %+v, exec = %+v", c.Git, c.Exec)
	}
}
