package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The stub run gives a scripted model one task in a small Go repo, so CI
// covers the worktree, exec, transcript and grading wiring with no key. The
// repo's issue asks for Max, and its fix commit adds max.go and max_test.go.

var stubBase = map[string]string{
	"go.mod": "module example.com/stats\n\ngo 1.22\n",
	"stats/stats.go": `// Package stats has small helpers over integer slices.
package stats

// Sum returns the total of xs.
func Sum(xs []int) int {
	total := 0
	for _, x := range xs {
		total += x
	}
	return total
}
`,
	"stats/stats_test.go": `package stats

import "testing"

func TestSum(t *testing.T) {
	if got := Sum([]int{1, 2, 3}); got != 6 {
		t.Errorf("Sum = %d, want 6", got)
	}
}
`,
}

const stubMax = `package stats

// Max returns the largest element of xs, or 0 for an empty slice.
func Max(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, x := range xs[1:] {
		if x > m {
			m = x
		}
	}
	return m
}
`

var stubFix = map[string]string{
	"stats/max.go": stubMax,
	"stats/max_test.go": `package stats

import "testing"

func TestMax(t *testing.T) {
	cases := []struct {
		in   []int
		want int
	}{{nil, 0}, {[]int{-3, -1, -2}, -1}, {[]int{4, 9, 2}, 9}}
	for _, c := range cases {
		if got := Max(c.in); got != c.want {
			t.Errorf("Max(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}
`,
}

// stubCheck is the stub task's behavior check. It reaches the change only
// through Max, the name the issue gives.
const stubCheck = `package stats

import "testing"

func TestCheckMax(t *testing.T) {
	if Max(nil) != 0 || Max([]int{-3, -1, -2}) != -1 || Max([]int{4, 9, 2}) != 9 {
		t.Error("Max is wrong")
	}
}
`

const stubWorkspace = `{
  "exec": {
    "sandbox": "unconfined",
    "commands": [
      { "name": "test", "argv": ["go", "test", "./..."], "description": "Run the tests.", "readOnly": true, "timeout": "2m" }
    ],
    "shell": {
      "rules": [
        { "prefix": ["git", "push"], "decision": "prompt", "justification": "publishes the branch" }
      ]
    }
  }
}
`

// stubTasks builds the stub repo, config and workspace under dir, and
// returns a task file for them. The config points at modelURL.
func stubTasks(dir, modelURL string) (*TaskFile, error) {
	repo := filepath.Join(dir, "repo")
	write := func(files map[string]string) error {
		for name, body := range files {
			p := filepath.Join(repo, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	git := func(args ...string) (string, error) {
		return run(repo, "git", append([]string{"-c", "user.name=stub", "-c", "user.email=stub@example.com"}, args...)...)
	}
	if err := write(stubBase); err != nil {
		return nil, err
	}
	steps := [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}}
	for _, s := range steps {
		if _, err := git(s...); err != nil {
			return nil, err
		}
	}
	base, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if err := write(stubFix); err != nil {
		return nil, err
	}
	for _, s := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "add Max"}} {
		if _, err := git(s...); err != nil {
			return nil, err
		}
	}
	fix, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	config := fmt.Sprintf(`{"maxSteps": 10, "connections": {"active": "stub", "connections": {"stub": {"baseUrl": %q, "model": "stub", "price": {"input": 1.0, "output": 2.0}}}}}`, modelURL)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(stubWorkspace), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "check_test.go"), []byte(stubCheck), 0o644); err != nil {
		return nil, err
	}
	return &TaskFile{
		Repo: repo, Config: filepath.Join(dir, "config.json"), Workspace: filepath.Join(dir, "workspace.json"),
		dir: dir,
		Tasks: []Task{{
			Issue: 1, PR: 2, Title: "stats: add Max",
			Body: "stats has Sum but no Max. Add `Max(xs []int) int`, returning 0 for an empty slice.",
			Base: strings.TrimSpace(base), Fix: strings.TrimSpace(fix),
			TestFiles:  []string{"stats/max_test.go"},
			Test:       []string{"go", "test", "./..."},
			CheckFiles: map[string]string{"check_test.go": "stats/coding_agent_check_test.go"},
			Checks:     []Check{{Name: "max", Test: []string{"go", "test", "-run", "^TestCheckMax$", "./stats"}}},
		}},
	}, nil
}

// stubReply is one scripted model turn: a tool call, or the final text.
type stubReply struct {
	tool string
	args any
	text string
}

// stubScript reads stats.go, writes max.go, runs the tests, tries to push,
// which exec refuses, and finishes.
var stubScript = []stubReply{
	{tool: "read_file", args: map[string]any{"path": "stats/stats.go"}},
	{tool: "write_file", args: map[string]any{"path": "stats/max.go", "content": stubMax}},
	{tool: "run_test", args: map[string]any{}},
	{tool: "shell", args: map[string]any{"command": []string{"git", "push"}}},
	{text: "Added stats.Max, which returns 0 for an empty slice. The tests pass."},
}

// stubModel serves an OpenAI-compatible streaming endpoint that answers each
// request with the next reply in stubScript, and 1000 prompt tokens and 100
// completion tokens of usage.
func stubModel() *httptest.Server {
	var mu sync.Mutex
	next := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		if next >= len(stubScript) {
			mu.Unlock()
			http.Error(w, "the stub script has no more replies", http.StatusInternalServerError)
			return
		}
		rep := stubScript[next]
		next++
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		send := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		choice := func(delta map[string]any, finish any) map[string]any {
			return map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
		}
		if rep.tool != "" {
			args, _ := json.Marshal(rep.args)
			send(choice(map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": fmt.Sprintf("call_%d", next), "type": "function",
				"function": map[string]any{"name": rep.tool, "arguments": string(args)},
			}}}, nil))
			send(choice(map[string]any{}, "tool_calls"))
		} else {
			send(choice(map[string]any{"content": rep.text}, nil))
			send(choice(map[string]any{}, "stop"))
		}
		send(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 100}})
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}
