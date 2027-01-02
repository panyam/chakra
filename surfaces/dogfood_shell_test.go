package surfaces

import (
	"context"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// The checked-in dogfood files decide which shell commands run, which ask and
// which are refused.
func TestDogfoodShellAsksBeforeTheRiskyCommands(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, remote := filepath.Join(base, "repo"), filepath.Join(base, "remote.git")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "--bare", remote},
		{"init", "-qb", "main", root},
		{"-C", root, "config", "user.name", "T"},
		{"-C", root, "config", "user.email", "t@example.com"},
		{"-C", root, "remote", "add", "origin", remote},
		{"-C", root, "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := osexec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	for path, body := range map[string]string{filepath.Join(root, "a.txt"): "a\n", filepath.Join(base, "outside.txt"): "private\n"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dogfood := filepath.Join("..", "examples", "dogfood")
	f, err := LoadWorkspaceFile(filepath.Join(dogfood, "workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	ws := WorkspaceConfig{Roots: []string{root}, NoCheckpoint: true}
	if err := f.Apply(&ws); err != nil {
		t.Fatal(err)
	}
	ws.LanguageServers, ws.RepoMap, ws.Exec.Commands = nil, false, nil
	ws.Exec.WritePaths = []string{} // the default has the temp dir, where the remote is
	sandboxed := runtime.GOOS == "darwin" && canSandbox()
	if !sandboxed {
		ws.Exec.Sandbox = exec.Unconfined()
	}
	exts, err := WorkspaceExtensions(ws)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(filepath.Join(dogfood, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Connections, cfg.Model = nil, host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}
	cfg.Roots = []string{root}

	const runs, asks, refused = "runs", "asks", "is refused"
	for _, tc := range []struct {
		command  []string
		escalate bool
		want     string
		says     string
	}{
		{[]string{"git", "status", "--short"}, false, runs, "a.txt"},
		{[]string{"git", "add", "a.txt"}, false, runs, "exited 0"},
		{[]string{"cat", "a.txt"}, false, runs, "exited 0"},
		{[]string{"cat", "../outside.txt"}, false, asks, "private"},
		{[]string{"bash", "-lc", "cd sub && cat ../a.txt"}, false, runs, "exited 0"},
		{[]string{"bash", "-lc", "cd .. && cat outside.txt"}, false, asks, "private"},
		{[]string{"bash", "-lc", "cd sub && touch b.txt"}, false, asks, "exited 0"},
		{[]string{"git", "switch", "-qc", "work"}, false, asks, "exited 0"},
		{[]string{"git", "commit", "-qm", "second"}, false, asks, "exited 0"},
		{[]string{"git", "push", "--force", "origin", "work"}, true, refused, "rewrites shared history"},
		{[]string{"git", "push", "origin", "work"}, true, asks, "exited 0"},
		{[]string{"gh", "--version"}, true, asks, ""},
		{[]string{"bash", "-lc", "git status && git push -f origin work"}, false, refused, "rewrites shared history"},
	} {
		name := strings.Join(tc.command, " ")
		args := map[string]any{"command": tc.command}
		if tc.escalate {
			args["escalate"], args["justification"] = true, "needs the network"
		}
		raw, err := core.MarshalJSON(args)
		if err != nil {
			t.Fatal(err)
		}
		stub := chakratest.NewStubProvider(
			chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c", Name: exec.ShellTool, Args: core.NewRawJSON(raw)}}},
			chakratest.StubTurn{Text: "done"})
		asked := 0
		ui := func(context.Context, core.ElicitationRequest) (core.ElicitationResult, error) {
			asked++
			return core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
		}
		app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithExtension(exts...), host.WithElicitationUI(ui))
		if err != nil {
			t.Fatal(err)
		}
		if err := app.RunTurn(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		app.Close()
		reqs := stub.Requests()
		msgs := reqs[len(reqs)-1].Messages
		out := msgs[len(msgs)-1].Text
		got := runs
		if asked > 0 {
			got = asks
		} else if !strings.Contains(out, " exited ") {
			got = refused
		}
		if got != tc.want || !strings.Contains(out, tc.says) {
			t.Errorf("%s %s, want it %s and %q in:\n%s", name, got, tc.want, tc.says, out)
		}
	}
	out, err := osexec.Command("git", "-C", remote, "log", "--format=%s", "work").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "second") {
		t.Errorf("the pushed branch has %q, %v", out, err)
	}
}
