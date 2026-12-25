// Behavior checks for #506, through the workspace extensions. They use only
// names that exist at the base commit (surfaces.WorkspaceExtensions,
// WorkspaceConfig, exec.Config, exec.ShellConfig, exec.Unconfined,
// host.NewApp, WithRoots, App.Dispatch), plus the "/add-dir <path>" command
// the issue gives.
package surfaces_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

// checkWorkspace builds an App over one root ws, with the file tools and the
// shell tool, and returns the tool source of the extension named want.
func checkWorkspace(t *testing.T, ws string, noCheckpoint bool, want string) (*host.App, agent.ToolSource) {
	t.Helper()
	exts, err := surfaces.WorkspaceExtensions(surfaces.WorkspaceConfig{
		Roots:        []string{ws},
		NoCheckpoint: noCheckpoint,
		Exec:         &exec.Config{Sandbox: exec.Unconfined(), Shell: &exec.ShellConfig{}},
	})
	if err != nil {
		t.Fatalf("WorkspaceExtensions: %v", err)
	}
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test"}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""),
		host.WithProvider(chakratest.NewStubProvider()), host.WithExtension(exts...), host.WithRoots(ws))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(app.Close)
	for _, e := range exts {
		if e.Name() == want {
			src, err := e.Tools()
			if err != nil {
				t.Fatal(err)
			}
			return app, src
		}
	}
	t.Fatalf("no %q extension in the workspace", want)
	return nil, nil
}

func checkText(res *core.ToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

// TestCheckAddDirWidensFileTools: read_file refuses a file in a sibling
// folder, then /add-dir names the folder, and read_file returns the file.
// It runs with and without checkpoint, which wraps the file tools.
func TestCheckAddDirWidensFileTools(t *testing.T) {
	for _, noCheckpoint := range []bool{false, true} {
		ws, sib := t.TempDir(), t.TempDir()
		note := filepath.Join(sib, "note.txt")
		if err := os.WriteFile(note, []byte("from the sibling\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		app, files := checkWorkspace(t, ws, noCheckpoint, "files")
		read := func() *core.ToolResult {
			res, err := files.Call(context.Background(), "read_file", map[string]any{"path": note})
			if err != nil {
				t.Fatalf("read_file dispatch: %v", err)
			}
			return res
		}
		if res := read(); !res.IsError {
			t.Fatalf("noCheckpoint=%v: read_file outside the roots worked before /add-dir", noCheckpoint)
		}
		if _, err := app.Dispatch(context.Background(), "/add-dir "+sib); err != nil {
			t.Fatalf("noCheckpoint=%v: /add-dir: %v", noCheckpoint, err)
		}
		res := read()
		if res.IsError {
			t.Fatalf("noCheckpoint=%v: read_file after /add-dir refused: %s", noCheckpoint, checkText(res))
		}
		if !strings.Contains(checkText(res), "from the sibling") {
			t.Errorf("noCheckpoint=%v: read_file after /add-dir returned %q", noCheckpoint, checkText(res))
		}
	}
}

// TestCheckAddDirWidensExec: a shell call with its workdir in a sibling
// folder is refused, then /add-dir names the folder, and the same call runs
// there.
func TestCheckAddDirWidensExec(t *testing.T) {
	ws := t.TempDir()
	sib := filepath.Join(t.TempDir(), "check-sibling")
	if err := os.Mkdir(sib, 0o755); err != nil {
		t.Fatal(err)
	}
	app, sh := checkWorkspace(t, ws, true, "exec")
	call := func() *core.ToolResult {
		res, err := sh.Call(context.Background(), "shell", map[string]any{"command": []any{"pwd"}, "workdir": sib})
		if err != nil {
			t.Fatalf("shell dispatch: %v", err)
		}
		return res
	}
	if res := call(); !res.IsError {
		t.Fatalf("shell with a workdir outside the roots ran before /add-dir: %s", checkText(res))
	}
	if _, err := app.Dispatch(context.Background(), "/add-dir "+sib); err != nil {
		t.Fatalf("/add-dir: %v", err)
	}
	res := call()
	if res.IsError {
		t.Fatalf("shell with its workdir in the added folder refused: %s", checkText(res))
	}
	if !strings.Contains(checkText(res), "check-sibling") {
		t.Errorf("pwd in the added folder printed %q", checkText(res))
	}
}
