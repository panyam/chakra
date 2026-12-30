package files

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// outsideFixture is a workspace beside a home directory with a .zshrc.
func outsideFixture(t *testing.T) (e *Extension, base string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		"work/a.go": "package a // alias\n", "home/.zshrc": "alias ll='ls -l'\n", "home/.netrc": "password alias\n",
	} {
		full := filepath.Join(base, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"work/rc": "../home/.zshrc", "home/escape": "../work/a.go", "home/link": ".netrc"} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	e, err = New(Config{Roots: []string{filepath.Join(base, "work")}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.src.Close() })
	return e, base
}

// underPolicy calls a tool behind a policy gate with a fixed answer. With no
// gate at all, answer is nil.
func underPolicy(t *testing.T, e *Extension, tool string, args map[string]any, allow *bool) (text string, ok bool) {
	t.Helper()
	raw, err := core.MarshalRawJSON(args)
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, info agent.ToolCallInfo) (*core.ToolResult, error) {
		var in map[string]any
		if err := json.Unmarshal(info.Call.Args.Raw(), &in); err != nil {
			t.Fatal(err)
		}
		return e.src.Call(ctx, info.Call.Name, in)
	}
	info := agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: tool, Args: raw}}
	var res *core.ToolResult
	if allow == nil {
		res, err = run(context.Background(), info)
	} else {
		g, gerr := agent.NewPolicyGate(agent.PolicyGateConfig{Reach: e.Reach, Decider: agent.PolicyDeciderFunc(
			func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
				return agent.PolicyDecision{Allow: *allow || len(req.NotGiven()) == 0}, nil
			})})
		if gerr != nil {
			t.Fatal(gerr)
		}
		res, err = g.WrapToolCall(context.Background(), info, run)
	}
	if err != nil {
		return err.Error(), false
	}
	return res.Content[0].Text, !res.IsError
}

func TestReadsOutsideTheRootsFollowThePolicy(t *testing.T) {
	e, base := outsideFixture(t)
	yes, no := true, false
	home := filepath.Join(base, "home")
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		want       string
	}{
		{"an absolute path", "read_file", map[string]any{"path": filepath.Join(home, ".zshrc")}, "alias ll="},
		{"a home path", "read_file", map[string]any{"path": "~/.zshrc"}, "alias ll="},
		{"a relative path", "read_file", map[string]any{"path": "../home/.zshrc"}, "alias ll="},
		{"a link inside pointing out", "read_file", map[string]any{"path": "rc"}, "alias ll="},
		{"a link outside", "read_file", map[string]any{"path": "~/link"}, "password alias"},
		{"a listing", "list_files", map[string]any{"dir": "~"}, filepath.Join(home, ".netrc")},
		{"a search", "search_files", map[string]any{"dir": "~", "query": "password"}, filepath.Join(home, ".netrc") + ":1:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if text, ok := underPolicy(t, e, c.tool, c.args, &yes); !ok || !strings.Contains(text, c.want) {
				t.Errorf("allowed: ok %v, %q, want %q", ok, text, c.want)
			}
			if text, ok := underPolicy(t, e, c.tool, c.args, &no); ok {
				t.Errorf("refused by the policy, and it returned %q", text)
			}
			if text, ok := underPolicy(t, e, c.tool, c.args, nil); ok {
				t.Errorf("no policy, and it returned %q", text)
			}
		})
	}
}

// An allowed search stays in the directory the policy saw. It reads through
// no link that leaves it.
func TestAnOutsideSearchFollowsNoLinkOut(t *testing.T) {
	e, _ := outsideFixture(t)
	yes := true
	text, ok := underPolicy(t, e, "search_files", map[string]any{"dir": "~", "query": "package a"}, &yes)
	if !ok || strings.Contains(text, "a.go:") || strings.Contains(text, "escape:1") {
		t.Errorf("ok %v, %q, want no match through the link", ok, text)
	}
}

// Writes stay in the roots under every policy, and report nothing, so nobody
// is asked about a call that is refused anyway.
func TestWritesOutsideTheRootsAreRefusedUnderAnyPolicy(t *testing.T) {
	e, base := outsideFixture(t)
	yes := true
	path := filepath.Join(base, "home", ".zshrc")
	hash := Hash("alias ll='ls -l'\n")
	for tool, args := range map[string]map[string]any{
		"write_file":  {"path": path, "content": "x", "expect_hash": hash},
		"edit_file":   {"path": "~/.zshrc", "expect_hash": hash, "edits": []any{map[string]any{"old": "alias", "new": "x"}}},
		"delete_file": {"path": path, "expect_hash": hash},
		"apply_patch": {"input": "*** Begin Patch\n*** Delete File: " + path + "\n*** End Patch"},
	} {
		text, ok := underPolicy(t, e, tool, args, &yes)
		if ok || !strings.Contains(text, "outside every workspace root. Its folder has to be added") {
			t.Errorf("%s: ok %v, %q, want a refusal", tool, ok, text)
		}
		raw, _ := core.MarshalRawJSON(args)
		if got := e.Reach(context.Background(), agent.ToolCallInfo{Call: agent.ToolCall{Name: tool, Args: raw}}); got != nil {
			t.Errorf("%s reports %v", tool, got)
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "alias ll='ls -l'\n" {
		t.Fatalf("the outside file changed: %q, %v", b, err)
	}
}

func TestAnOutsideDeviceIsNotRead(t *testing.T) {
	e, _ := outsideFixture(t)
	yes := true
	if text, ok := underPolicy(t, e, "read_file", map[string]any{"path": "/dev/zero"}, &yes); ok || !strings.Contains(text, "not a regular file") {
		t.Errorf("ok %v, %q", ok, text)
	}
}
