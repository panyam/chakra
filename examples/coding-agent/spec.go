package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A spec describes a task's behavior from its issue, as cases that run
// agentchat headless against a scripted model and an MCP server, then check
// the JSON frames it prints. The cases never name a Go identifier, so the
// PR's fix, the agent's change and the base commit are graded the same way.

// SpecFile holds one task's cases.
type SpecFile struct {
	Issue int        `json:"issue"`
	Cases []SpecCase `json:"cases"`
}

// SpecCase is one behavior. Source says where it comes from:
//
//   - "issue": Quote holds the issue sentence it tests.
//   - "guard": base already behaves this way, and the change must keep it.
//   - "extension": neither the issue nor base asks for it. Why says who
//     decided it belongs in the spec.
type SpecCase struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Quote  string `json:"quote,omitempty"`
	Why    string `json:"why,omitempty"`
	// Assumes records a name the case needs that neither base nor the issue
	// gives, such as a config key. A tree can fail such a case for the
	// name alone, so the report marks it.
	Assumes string          `json:"assumes,omitempty"`
	Config  json.RawMessage `json:"config,omitempty"`
	Script  []SpecReply     `json:"script"`
	Expect  []Expect        `json:"expect"`
}

// SpecReply is one scripted model turn: tool calls, or the final text.
type SpecReply struct {
	Calls []SpecCall `json:"calls,omitempty"`
	Text  string     `json:"text,omitempty"`
}

// SpecCall is one tool call in a scripted turn. ID is the call's id, when
// the case needs a given one; empty means a unique id.
type SpecCall struct {
	ID   string          `json:"id,omitempty"`
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Expect checks the frames. Where picks frames, and each value is a matcher
// on the dotted path that keys it. Every picked frame must satisfy All, and
// at least Min frames must be picked (default 1). With None set, no frame
// may be picked. Exit, when set, is the summary frame's exit code.
//
// A matcher is a literal value, "!" (present and non-empty), "!v" (not v),
// "*v" (ends with v), ">=n" or "<=n" (a number at least or at most n), or ""
// (missing or empty).
type Expect struct {
	Desc  string            `json:"desc"`
	Where map[string]string `json:"where,omitempty"`
	All   map[string]string `json:"all,omitempty"`
	Min   *int              `json:"min,omitempty"`
	Max   *int              `json:"max,omitempty"`
	None  bool              `json:"none,omitempty"`
	Exit  *int              `json:"exit,omitempty"`
}

func loadSpec(path string) (*SpecFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s SpecFile
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, c := range s.Cases {
		switch {
		case c.Source == "issue" && c.Quote == "":
			return nil, fmt.Errorf("%s: case %s comes from the issue but quotes no sentence", path, c.ID)
		case c.Source == "extension" && c.Why == "":
			return nil, fmt.Errorf("%s: extension case %s says no why", path, c.ID)
		case len(c.Expect) == 0:
			return nil, fmt.Errorf("%s: case %s expects nothing", path, c.ID)
		case c.Source != "issue" && c.Source != "guard" && c.Source != "extension":
			return nil, fmt.Errorf("%s: case %s has source %q, want issue, guard or extension", path, c.ID, c.Source)
		}
	}
	return &s, nil
}

// frame is one decoded --json line, kept as a generic tree for path lookup.
type frame map[string]any

func parseFrames(out []byte) []frame {
	var fs []frame
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var f frame
		if json.Unmarshal(sc.Bytes(), &f) == nil && f["kind"] != nil {
			fs = append(fs, f)
		}
	}
	return fs
}

// lookup follows a dotted path, and returns the scalar there as a string,
// or "" when the path is missing or null.
func lookup(f frame, path string) string {
	var cur any = map[string]any(f)
	for _, k := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[k]
	}
	switch v := cur.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64, bool:
		return fmt.Sprint(v)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func match(got, want string) bool {
	switch {
	case want == "!":
		return got != ""
	case strings.HasPrefix(want, "!"):
		return got != want[1:]
	case strings.HasPrefix(want, "*"):
		return strings.HasSuffix(got, want[1:])
	case strings.HasPrefix(want, ">="), strings.HasPrefix(want, "<="):
		var g, n float64
		if _, err := fmt.Sscan(got, &g); err != nil {
			return false
		}
		if _, err := fmt.Sscan(want[2:], &n); err != nil {
			return false
		}
		if want[0] == '>' {
			return g >= n
		}
		return g <= n
	}
	return got == want
}

func matchAll(f frame, ms map[string]string) bool {
	for path, want := range ms {
		if !match(lookup(f, path), want) {
			return false
		}
	}
	return true
}

// check returns "" when the frames meet e, else what went wrong.
func (e Expect) check(fs []frame) string {
	if e.Exit != nil {
		for i := len(fs) - 1; i >= 0; i-- {
			if fs[i]["kind"] == "summary" {
				if got := lookup(fs[i], "payload.exitCode"); got != fmt.Sprint(*e.Exit) {
					return fmt.Sprintf("exit code %s, want %d", got, *e.Exit)
				}
				break
			}
		}
	}
	if e.Where == nil {
		return ""
	}
	var picked []frame
	for _, f := range fs {
		if matchAll(f, e.Where) {
			picked = append(picked, f)
		}
	}
	if e.None {
		if len(picked) > 0 {
			return fmt.Sprintf("%d frames match, want none", len(picked))
		}
		return ""
	}
	min := 1
	if e.Min != nil {
		min = *e.Min
	}
	if len(picked) < min {
		return fmt.Sprintf("%d frames match, want at least %d", len(picked), min)
	}
	if e.Max != nil && len(picked) > *e.Max {
		return fmt.Sprintf("%d frames match, want at most %d", len(picked), *e.Max)
	}
	keys := make([]string, 0, len(e.All))
	for k := range e.All {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, f := range picked {
		for _, path := range keys {
			if got := lookup(f, path); !match(got, e.All[path]) {
				return fmt.Sprintf("%s %q, want %q", path, got, e.All[path])
			}
		}
	}
	return ""
}

// caseResult is one case on one tree: "" when every expectation held.
type caseResult struct {
	Fail string
	Log  string
}

// tree is a chakra source tree with agentchat built from it.
type tree struct {
	Label     string
	Dir       string
	Agentchat string
}

// prepareTree extracts commit from repo into dir, applies diff when given,
// and builds agentchat there.
func prepareTree(ctx context.Context, repo, commit, diff, dir, label string) (*tree, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	archive := exec.CommandContext(ctx, "git", "-C", repo, "archive", commit)
	untar := exec.CommandContext(ctx, "tar", "-x", "-C", dir)
	pipe, err := archive.StdoutPipe()
	if err != nil {
		return nil, err
	}
	untar.Stdin = pipe
	if err := untar.Start(); err != nil {
		return nil, err
	}
	if err := archive.Run(); err != nil {
		return nil, fmt.Errorf("git archive %s: %w", commit, err)
	}
	if err := untar.Wait(); err != nil {
		return nil, err
	}
	if diff != "" {
		abs, err := filepath.Abs(diff)
		if err != nil {
			return nil, err
		}
		if out, err := run(dir, "git", "apply", abs); err != nil {
			return nil, fmt.Errorf("apply %s: %v\n%s", diff, err, out)
		}
	}
	bin := filepath.Join(dir, "agentchat")
	if out, err := run(filepath.Join(dir, "surfaces", "chat"), "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("build agentchat in %s: %v\n%s", label, err, out)
	}
	return &tree{Label: label, Dir: dir, Agentchat: bin}, nil
}

// runCase runs one case on one tree, and writes its frames under logDir.
func runCase(ctx context.Context, t *tree, c SpecCase, logDir string) caseResult {
	mcp := specMCPServer()
	defer mcp.Close()
	model := scriptedModel(c.Script)
	defer model.Close()

	cfg := map[string]any{
		"maxSteps": 20,
		"connections": map[string]any{"active": "stub", "connections": map[string]any{
			"stub": map[string]any{"baseUrl": model.URL, "model": "stub"},
		}},
		"servers": []any{map[string]any{"id": "test", "url": mcp.URL + "/mcp"}},
	}
	if len(c.Config) > 0 {
		var extra map[string]any
		if err := json.Unmarshal(c.Config, &extra); err != nil {
			return caseResult{Fail: "config: " + err.Error()}
		}
		for k, v := range extra {
			cfg[k] = v
		}
	}
	dir := filepath.Join(logDir, t.Label, c.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return caseResult{Fail: err.Error()}
	}
	cfgPath := filepath.Join(dir, "config.json")
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		return caseResult{Fail: err.Error()}
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, t.Agentchat, "exec", "--config", cfgPath, "-p", "go", "--json", "--approve", "allow")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	framesPath := filepath.Join(dir, "frames.jsonl")
	os.WriteFile(framesPath, stdout.Bytes(), 0o644)
	os.WriteFile(filepath.Join(dir, "stderr.log"), stderr.Bytes(), 0o644)

	fs := parseFrames(stdout.Bytes())
	var reqs bytes.Buffer
	for _, req := range model.seen() {
		b, _ := json.Marshal(map[string]any{"kind": "model-request", "payload": req})
		reqs.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, "requests.jsonl"), reqs.Bytes(), 0o644)
	fs = append(fs, parseFrames(reqs.Bytes())...)
	if len(fs) == 0 {
		return caseResult{Fail: fmt.Sprintf("no frames (%v): %s", runErr, firstLine(stderr.String())), Log: framesPath}
	}
	for _, e := range c.Expect {
		if msg := e.check(fs); msg != "" {
			return caseResult{Fail: e.Desc + ": " + msg, Log: framesPath}
		}
	}
	return caseResult{Log: framesPath}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// candidate is a tree to grade beside base and fix: the agent's diff for
// the task, applied at base.
type candidate struct {
	Label string
	Diff  string
}

// runSpec grades base, fix and each candidate against one task's spec, and
// writes a table to w.
func runSpec(ctx context.Context, tf *TaskFile, task Task, spec *SpecFile, cands []candidate, out string, w io.Writer) error {
	work := filepath.Join(out, fmt.Sprintf("spec-%d", task.Issue))
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	trees := []*tree{}
	add := func(commit, diff, label string) error {
		t, err := prepareTree(ctx, tf.path(tf.Repo), commit, diff, filepath.Join(work, "trees", label), label)
		if err != nil {
			return err
		}
		trees = append(trees, t)
		return nil
	}
	if err := add(task.Base, "", "base"); err != nil {
		return err
	}
	if err := add(task.Fix, "", "fix"); err != nil {
		return err
	}
	for _, c := range cands {
		if err := add(task.Base, c.Diff, c.Label); err != nil {
			fmt.Fprintf(w, "#%d %s: %v\n", task.Issue, c.Label, err)
		}
	}

	logDir := filepath.Join(work, "runs")
	fmt.Fprintf(w, "#%d spec (%d cases)\n", task.Issue, len(spec.Cases))
	row := fmt.Sprintf("  %-34s %-9s", "case", "source")
	for _, t := range trees {
		row += fmt.Sprintf(" %-9s", t.Label)
	}
	fmt.Fprintln(w, strings.TrimRight(row, " "))
	pass := make([]int, len(trees))
	var fails, assumed []string
	for _, c := range spec.Cases {
		src := c.Source
		if c.Assumes != "" {
			src += "*"
			assumed = append(assumed, fmt.Sprintf("  * %s assumes %s", c.ID, c.Assumes))
		}
		row = fmt.Sprintf("  %-34s %-9s", c.ID, src)
		for i, t := range trees {
			r := runCase(ctx, t, c, logDir)
			mark := "PASS"
			if r.Fail != "" {
				mark = "FAIL"
				fails = append(fails, fmt.Sprintf("  %s on %s: %s", c.ID, t.Label, r.Fail))
			} else {
				pass[i]++
			}
			row += fmt.Sprintf(" %-9s", mark)
		}
		fmt.Fprintln(w, strings.TrimRight(row, " "))
	}
	row = fmt.Sprintf("  %-34s %-9s", "total", "")
	for i := range trees {
		row += fmt.Sprintf(" %-9s", fmt.Sprintf("%d/%d", pass[i], len(spec.Cases)))
	}
	fmt.Fprintln(w, strings.TrimRight(row, " "))
	for _, a := range assumed {
		fmt.Fprintln(w, a)
	}
	for _, f := range fails {
		fmt.Fprintln(w, f)
	}
	fmt.Fprintf(w, "  frames: %s\n", logDir)
	return nil
}
