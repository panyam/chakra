package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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

// stubSpec is the stub task's spec. It reaches the change only through Max,
// the name the issue gives.
var stubSpec = Spec{
	Issue: 1,
	Cases: []Case{
		{
			ID:     "max",
			Source: Issue("Add `Max(xs []int) int`"),
			Do:     func(l *Lab) error { return stubMaxIs(l, "{4, 9, 2} 9", "{-3, -1, -2} -1") },
		},
		{
			ID:     "max-of-nothing",
			Source: Issue("returning 0 for an empty slice"),
			Do:     func(l *Lab) error { return stubMaxIs(l, "{} 0") },
		},
		{
			ID:     "sum",
			Source: Guard("stats has Sum"),
			Do: func(l *Lab) error {
				r, err := l.Command(".", nil, "go", "test", "-v", "-run", "^TestSum$", "./stats")
				if err == nil && !strings.Contains(r.Out, "--- PASS: TestSum") {
					err = fmt.Errorf("%s", strings.TrimSpace(r.Out))
				}
				return err
			},
		},
	},
}

// stubMaxIs calls the tree's Max on lists, each written as "{1, 2} 2" for
// a list and its answer.
func stubMaxIs(l *Lab, lists ...string) error {
	test := "package stats\n\nimport \"testing\"\n\nfunc TestSpecMax(t *testing.T) {\n"
	for _, s := range lists {
		i := strings.LastIndex(s, " ")
		test += fmt.Sprintf("\tif got := Max([]int%s); got != %s {\n\t\tt.Fatalf(\"Max(%s) = %%d, want %s\", got)\n\t}\n", s[:i], s[i+1:], s[:i], s[i+1:])
	}
	file, overlay := filepath.Join(l.Dir, "spec_test.go"), filepath.Join(l.Dir, "overlay.json")
	if err := os.WriteFile(file, []byte(test+"}\n"), 0o644); err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(l.Tree, "stats", "spec_test.go"): file}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(overlay, b, 0o644); err != nil {
		return err
	}
	r, err := l.Command(".", nil, "go", "test", "-v", "-count=1", "-overlay", overlay, "-run", "^TestSpecMax$", "./stats")
	if err == nil && !strings.Contains(r.Out, "--- PASS: TestSpecMax") {
		err = fmt.Errorf("%s", strings.TrimSpace(r.Out))
	}
	return err
}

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

// stubConfig is a config whose one connection is the scripted model at modelURL.
func stubConfig(modelURL string) string {
	return fmt.Sprintf(`{"maxSteps": 10, "connections": {"active": "stub", "connections": {"stub": {"baseUrl": %q, "model": "stub", "price": {"input": 1.0, "output": 2.0}}}}}`, modelURL)
}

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
	config := stubConfig(modelURL)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(stubWorkspace), 0o644); err != nil {
		return nil, err
	}
	return &TaskFile{
		Repo: repo, Config: filepath.Join(dir, "config.json"), Workspace: filepath.Join(dir, "workspace.json"),
		dir: dir,
		Tasks: []Task{{
			Issue: 1, PR: 2, Title: "stats: add Max",
			Body: "stats has Sum but no Max. Add `Max(xs []int) int`, returning 0 for an empty slice.",
			Base: strings.TrimSpace(base), Fix: strings.TrimSpace(fix),
			TestFiles: []string{"stats/max_test.go"},
			Test:      []string{"go", "test", "./..."},
			ownSpec:   &stubSpec,
		}},
	}, nil
}

// stubReply is one scripted model turn: a tool call, or the final text.
type stubReply struct {
	tool string
	args any
	text string
	// cut sends half of text and closes the connection. The same call then comes
	// again, and the next reply answers it (#806).
	cut bool
	// handEdited holds this reply back until somebody has made stubHandEdit.
	handEdited bool
	// reads is what the request has to have in it.
	reads []string
}

// The second stub task has somebody edit stats.go by hand, after the agent read
// it and before the agent edits another line of it (#780).
const stubHandIssue = 3

var stubHandEdit = HandEdit{
	File: "stats/stats.go",
	Old:  "small helpers over integer slices.",
	New:  "small helpers over integer slices, typed by hand.",
}

var stubHandSpec = Spec{
	Issue: stubHandIssue,
	Cases: []Case{{
		ID:     "doc",
		Source: Issue("Say in Sum's doc comment that an empty slice gives 0"),
		Do: func(l *Lab) error {
			b, err := os.ReadFile(filepath.Join(l.Tree, "stats", "stats.go"))
			if err == nil && !strings.Contains(string(b), "// Sum returns the total of xs, or 0") {
				err = fmt.Errorf("Sum's comment doesn't say it:\n%s", b)
			}
			return err
		},
	}},
}

// stubHandTask is the second task, in the same repo as the first. Only the
// scripted run has it.
func stubHandTask(first Task) Task {
	return Task{
		Issue: stubHandIssue, PR: 4, Title: "stats: say what Sum returns for no numbers",
		Body: "Say in Sum's doc comment that an empty slice gives 0.",
		Base: first.Base, Fix: first.Fix,
		Test:     first.Test,
		HandEdit: &stubHandEdit,
		ownSpec:  &stubHandSpec,
	}
}

// stubHandScript reads stats.go and runs the tests. By then the file has changed,
// so its next request has the note about it. Its edit still gives the hash from
// the read, and the result shows the changed line.
var stubHandScript = []stubReply{
	{tool: "read_file", args: map[string]any{"path": "stats/stats.go"}},
	{tool: "run_test", args: map[string]any{}, handEdited: true},
	{tool: "edit_file", args: map[string]any{
		"path": "stats/stats.go", "expect_hash": readHash(stubBase["stats/stats.go"]),
		"edits": []any{map[string]any{"old": "// Sum returns the total of xs.", "new": "// Sum returns the total of xs, or 0 for an empty slice."}},
	}, reads: []string{"Files you have seen changed on disk", "stats.go (now ", "line 1"}},
	{text: "Sum's comment says so. Somebody also changed the package comment, and I kept that.",
		reads: []string{"this file also changed on disk", stubHandEdit.New}},
}

// stubScript reads stats.go, writes max.go and runs the tests. Its next reply
// breaks halfway. Then it tries to push, which exec refuses, and finishes.
var stubScript = []stubReply{
	{tool: "read_file", args: map[string]any{"path": "stats/stats.go"}},
	{tool: "write_file", args: map[string]any{"path": "stats/max.go", "content": stubMax}},
	{tool: "run_test", args: map[string]any{}},
	{text: "The tests pass, so next I", cut: true},
	{tool: "shell", args: map[string]any{"command": []string{"git", "push"}}},
	{text: "Added stats.Max, which returns 0 for an empty slice. The tests pass."},
}

// stubModel serves an OpenAI-compatible streaming endpoint that answers each
// request with the next reply in stubScript and then stubHandScript, and 1000
// prompt tokens and 100 completion tokens of usage. out is the run's -out.
func stubModel(out string) *httptest.Server {
	var mu sync.Mutex
	next := 0
	script := slices.Concat(stubScript, stubHandScript)
	edited := filepath.Join(out, strconv.Itoa(stubHandIssue), "repo", stubHandEdit.File)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if next >= len(script) {
			mu.Unlock()
			http.Error(w, "the stub script has no more replies", http.StatusInternalServerError)
			return
		}
		rep := script[next]
		next++
		mu.Unlock()
		for _, want := range rep.reads {
			if !strings.Contains(string(body), want) {
				http.Error(w, fmt.Sprintf("the request doesn't have %q", want), http.StatusBadRequest)
				return
			}
		}
		if rep.handEdited && !waitForText(r.Context(), edited, stubHandEdit.New) {
			http.Error(w, "nobody edited "+edited, http.StatusBadRequest)
			return
		}

		if rep.cut {
			cutSSE(w, rep.text)
			return
		}
		var calls []sseCall
		if rep.tool != "" {
			args, _ := json.Marshal(rep.args)
			calls = []sseCall{{id: fmt.Sprintf("call_%d", next), name: rep.tool, args: string(args)}}
		}
		writeSSE(w, calls, rep.text)
	}))
}

// cutSSE sends text as the start of a streamed reply and closes the connection.
func cutSSE(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	b, _ := json.Marshal(text)
	fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s}}]}\n\n", b)
	w.(http.Flusher).Flush()
	if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
		c.Close()
	}
}

// waitForText reports whether the file at path has text within ten seconds.
func waitForText(ctx context.Context, path, text string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), text) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// readHash is the hash read_file gives for text: the start of its SHA-256.
func readHash(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))[:12]
}
