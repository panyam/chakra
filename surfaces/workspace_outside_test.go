package surfaces

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// zshrcCalls are four ways a model reads ~/.zshrc. Each prints the file when
// it runs.
var zshrcCalls = []struct {
	name, tool string
	args       func(file string) any
}{
	{"read_file", "read_file", func(string) any { return map[string]any{"path": "~/.zshrc"} }},
	{"cat", exec.ShellTool, func(file string) any { return map[string]any{"command": []string{"cat", file}} }},
	{"a script", exec.ShellTool, func(string) any { return map[string]any{"command": []string{"sh", "-c", "cat ~/.zshrc | head -5"}} }},
	{"code the check can't read", exec.ShellTool, func(file string) any {
		return map[string]any{"command": []string{"sh", "-c", "F=$(echo " + file + "); cat $F"}}
	}},
}

// outsideRun is one session that makes one of zshrcCalls.
type outsideRun struct {
	asked []string
	read  bool
	told  string
}

func runOutside(t *testing.T, tool string, args func(string) any, set func(*AppSpec), yes bool) outsideRun {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	file := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(file, []byte("alias ll='ls -l'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := core.MarshalRawJSON(args(file))
	if err != nil {
		t.Fatal(err)
	}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: tool, Args: raw}}},
		chakratest.StubTurn{Text: "done"},
	)
	var run outsideRun
	ui := func(_ context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
		run.asked = append(run.asked, req.Message)
		return core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": yes}}, nil
	}
	spec := AppSpec{
		Config: &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test", Approval: &host.ApprovalConfig{Mode: "allow"}},
		Workspace: WorkspaceConfig{Roots: []string{t.TempDir()}, NoCheckpoint: true, NoInstructions: true, SkillDirs: []string{},
			Exec: &exec.Config{Sandbox: exec.Unconfined(), Shell: &exec.ShellConfig{}}},
		Options: []host.AppOption{host.WithProvider(stub), host.WithElicitationUI(ui)},
	}
	set(&spec)
	app, err := BuildApp(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "what aliases do I have in ~/.zshrc?"); err != nil {
		t.Fatal(err)
	}
	for _, m := range stub.Requests()[1].Messages {
		if m.Role == agent.RoleTool {
			run.told += m.Text
		}
	}
	run.read = strings.Contains(run.told, "alias ll=")
	return run
}

// Three policies, and each gives the file tools and the shell one answer
// (#737).
func TestEachPolicyAnswersTheFileToolsAndTheShellAlike(t *testing.T) {
	for _, p := range []struct {
		outside     string
		yes         bool
		asks, reads bool
	}{
		{host.OutsideAllow, true, false, true},
		{host.OutsideAsk, true, true, true},
		{host.OutsideAsk, false, true, false},
		{host.OutsideRefuse, true, false, false},
	} {
		for _, c := range zshrcCalls {
			t.Run(fmt.Sprintf("%s yes=%v/%s", p.outside, p.yes, c.name), func(t *testing.T) {
				got := runOutside(t, c.tool, c.args, func(s *AppSpec) { s.Config.Approval.Outside = p.outside }, p.yes)
				if got.read != p.reads || (len(got.asked) == 1) != p.asks || len(got.asked) > 1 {
					t.Errorf("read %v after questions %q, want read %v and a question: %v\nthe model was told %q", got.read, got.asked, p.reads, p.asks, got.told)
				}
				if p.asks && !strings.Contains(got.asked[0], "outside this session") && !strings.Contains(got.asked[0], "can't tell what this reaches") {
					t.Errorf("the question doesn't say why: %q", got.asked[0])
				}
			})
		}
	}
}

// A readable folder answers only the calls that are sure to read.
func TestAReadableFolderNeedsNoQuestion(t *testing.T) {
	remove := func(file string) any { return map[string]any{"command": []string{"rm", file}} }
	for _, outside := range []string{host.OutsideAsk, host.OutsideRefuse} {
		readable := func(dir string) func(*AppSpec) {
			return func(s *AppSpec) { s.Config.Approval.Outside, s.Config.Approval.Readable = outside, []string{dir} }
		}
		for _, c := range zshrcCalls[:3] {
			if got := runOutside(t, c.tool, c.args, readable("~/"), false); !got.read || len(got.asked) != 0 {
				t.Errorf("%s, %s: read %v after questions %q", outside, c.name, got.read, got.asked)
			}
			if got := runOutside(t, c.tool, c.args, readable("~/go"), false); got.read {
				t.Errorf("%s, %s: read a file beside the readable folder", outside, c.name)
			}
		}
		unsure := zshrcCalls[3]
		if got := runOutside(t, unsure.tool, unsure.args, readable("~/"), false); got.read {
			t.Errorf("%s, %s: read it", outside, unsure.name)
		}
		if got := runOutside(t, exec.ShellTool, remove, readable("~/"), false); (len(got.asked) == 1) != (outside == host.OutsideAsk) {
			t.Errorf("%s, rm: questions %q", outside, got.asked)
		}
	}
}

// AppSpec.Outside is agentweb's default. It yields to the config, and does
// nothing without a shell.
func TestTheSurfacesDefaultForOutside(t *testing.T) {
	read := zshrcCalls[0]
	for name, c := range map[string]struct {
		set   func(*AppSpec)
		reads bool
	}{
		"no default": {func(*AppSpec) {}, false},
		"allow":      {func(s *AppSpec) { s.Outside = host.OutsideAllow }, true},
		"allow with no approval block": {func(s *AppSpec) {
			s.Outside, s.Config.Approval = host.OutsideAllow, nil
		}, true},
		"the config refuses": {func(s *AppSpec) {
			s.Outside, s.Config.Approval.Outside = host.OutsideAllow, host.OutsideRefuse
		}, false},
		"no shell": {func(s *AppSpec) { s.Outside, s.Workspace.Exec = host.OutsideAllow, nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := runOutside(t, read.tool, read.args, c.set, true); got.read != c.reads || len(got.asked) != 0 {
				t.Errorf("read %v after %d questions, want %v and none", got.read, len(got.asked), c.reads)
			}
		})
	}
}

// The config file's key reaches the host.
func TestOutsideLoadsFromJSON(t *testing.T) {
	var cfg host.Config
	if err := json.Unmarshal([]byte(`{"approval": {"mode": "allow", "outside": "ask", "readable": ["~/m"]}}`), &cfg); err != nil || cfg.Approval.Outside != host.OutsideAsk || len(cfg.Approval.Readable) != 1 {
		t.Errorf("Outside = %q, %v", cfg.Approval.Outside, err)
	}
}
