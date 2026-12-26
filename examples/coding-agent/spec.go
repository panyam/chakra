package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// A spec describes a task's behavior from its issue, in Go. Each case runs
// agentchat headless against a scripted model and an MCP server, and its
// Check reads the JSON frames agentchat prints. Nothing here imports the
// agent's code, so the PR's fix, the agent's change and the base commit are
// graded the same way, whatever they name their types.

// Spec is one task's cases and fuzzers.
type Spec struct {
	Issue int
	Cases []Case
	Fuzz  []Fuzz
}

// Source says where a case comes from. Issue quotes the sentence it tests.
// Guard checks something base already does. Extension is neither, and says
// who decided it belongs.
type Source struct {
	Kind string
	Text string
}

func Issue(quote string) Source   { return Source{"issue", quote} }
func Guard(why string) Source     { return Source{"guard", why} }
func Extension(why string) Source { return Source{"extension", why} }

// Case is one behavior: a config merged into the base config, the model's
// replies in order, and a check on the run. Assumes records a name the case
// needs that neither base nor the issue gives, such as a config key. A tree
// can fail such a case for the name alone, so the report marks it.
type Case struct {
	ID      string
	Source  Source
	Assumes string
	Config  string
	Script  []SpecReply
	Check   func(Run) error
}

// Fuzz generates a config and a script from a seed, runs them, and checks
// the run against a reference model. A failing seed replays its script.
type Fuzz struct {
	ID      string
	Assumes string
	Gen     func(*rand.Rand) (config string, script []SpecReply)
	Check   func(config string, script []SpecReply, r Run) error
}

// SpecReply is one scripted model turn: tool calls, or the final text.
type SpecReply struct {
	Calls []SpecCall
	Text  string
}

// SpecCall is one tool call in a scripted turn. An empty ID gets a unique
// one.
type SpecCall struct {
	ID   string
	Tool string
	Args string
}

// Call is a turn with one call and a unique id.
func Call(tool, args string) SpecReply { return CallID("", tool, args) }

// CallID is a turn with one call and the given id.
func CallID(id, tool, args string) SpecReply {
	return SpecReply{Calls: []SpecCall{{ID: id, Tool: tool, Args: args}}}
}

// Text is a turn that answers in text.
func Text(s string) SpecReply { return SpecReply{Text: s} }

func describe(script []SpecReply) string {
	var parts []string
	for _, r := range script {
		if len(r.Calls) == 0 {
			parts = append(parts, fmt.Sprintf("%q", r.Text))
			continue
		}
		for _, c := range r.Calls {
			s := c.Tool
			if c.ID != "" {
				s += "#" + c.ID
			}
			var a struct{ Message string }
			if json.Unmarshal([]byte(c.Args), &a) == nil && a.Message != "" {
				s += "(" + a.Message + ")"
			}
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " → ")
}

// Run is what one case produced: agentchat's frames, decoded, and what the
// model was sent.
type Run struct {
	Events   []RunEvent
	Requests []modelRequest
	Exit     int
	Stderr   string
}

// RunEvent is a runner event from the main agent (Agent "main") or a child
// (Agent is its scope), with the ToolSource the host gave it.
type RunEvent struct {
	Agent  string
	Kind   string
	Step   int
	Tool   string
	CallID string
	Source string
	Stuck  *StuckInfo
}

// StuckInfo is a stuck event's finding: the steps that repeated.
type StuckInfo struct {
	Pattern string `json:"pattern"`
	Count   int    `json:"count"`
	Steps   []int  `json:"steps"`
}

// ToolEvents returns the events about a call, in order.
func (r Run) ToolEvents() []RunEvent {
	var out []RunEvent
	for _, e := range r.Events {
		if e.Tool != "" {
			out = append(out, e)
		}
	}
	return out
}

// Tool returns agent's events about calls to tool.
func (r Run) Tool(agent, tool string) []RunEvent {
	var out []RunEvent
	for _, e := range r.ToolEvents() {
		if e.Agent == agent && e.Tool == tool {
			out = append(out, e)
		}
	}
	return out
}

// Stuck returns the main agent's stuck findings, in order.
func (r Run) Stuck() []StuckInfo {
	var out []StuckInfo
	for _, e := range r.Events {
		if e.Agent == "main" && e.Kind == "stuck" && e.Stuck != nil {
			out = append(out, *e.Stuck)
		}
	}
	return out
}

// allSource fails unless evs has a begin and an outcome, all with want.
func allSource(evs []RunEvent, what, want string) error {
	if len(evs) < 2 {
		return fmt.Errorf("%s: %d tool events, want a begin and an outcome", what, len(evs))
	}
	for _, e := range evs {
		if e.Source != want {
			return fmt.Errorf("%s %s: ToolSource %q, want %q", what, e.Kind, e.Source, want)
		}
	}
	return nil
}

type eventJSON struct {
	Kind     string `json:"kind"`
	Step     int    `json:"step"`
	ToolCall *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"toolCall"`
	Stuck *StuckInfo `json:"stuck"`
}

// decodeRun reads agentchat's --json output.
func decodeRun(out []byte) Run {
	r := Run{Exit: -1}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var f struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &f) != nil {
			continue
		}
		var p struct {
			ToolSource  string
			RunnerEvent eventJSON
			SubAgent    struct {
				Scope string
				Event eventJSON
			}
			ExitCode *int `json:"exitCode"`
		}
		json.Unmarshal(f.Payload, &p)
		var agent string
		var ev eventJSON
		switch f.Kind {
		case "runner-event":
			agent, ev = "main", p.RunnerEvent
		case "sub-agent-event":
			agent, ev = p.SubAgent.Scope, p.SubAgent.Event
		case "summary":
			if p.ExitCode != nil {
				r.Exit = *p.ExitCode
			}
			continue
		default:
			continue
		}
		e := RunEvent{Agent: agent, Kind: ev.Kind, Step: ev.Step, Source: p.ToolSource, Stuck: ev.Stuck}
		if ev.ToolCall != nil {
			e.Tool, e.CallID = ev.ToolCall.Name, ev.ToolCall.ID
		}
		r.Events = append(r.Events, e)
	}
	return r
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

// runScript runs one config and script on one tree, and keeps its config,
// frames, requests and stderr in dir.
func runScript(ctx context.Context, t *tree, config string, script []SpecReply, dir string) (Run, error) {
	mcp := specMCPServer()
	defer mcp.Close()
	model := scriptedModel(script)
	defer model.Close()

	cfg := map[string]any{
		"maxSteps": 20,
		"connections": map[string]any{"active": "stub", "connections": map[string]any{
			"stub": map[string]any{"baseUrl": model.URL, "model": "stub"},
		}},
		"servers": []any{map[string]any{"id": "test", "url": mcp.URL + "/mcp"}},
	}
	if config != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(config), &extra); err != nil {
			return Run{}, fmt.Errorf("config: %w", err)
		}
		for k, v := range extra {
			cfg[k] = v
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Run{}, err
	}
	cfgPath := filepath.Join(dir, "config.json")
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		return Run{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, t.Agentchat, "exec", "--config", cfgPath, "-p", "go", "--json", "--approve", "allow")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	os.WriteFile(filepath.Join(dir, "frames.jsonl"), stdout.Bytes(), 0o644)
	os.WriteFile(filepath.Join(dir, "stderr.log"), stderr.Bytes(), 0o644)
	var reqs bytes.Buffer
	for _, req := range model.seen() {
		b, _ := json.Marshal(req)
		reqs.Write(append(b, '\n'))
	}
	os.WriteFile(filepath.Join(dir, "requests.jsonl"), reqs.Bytes(), 0o644)

	r := decodeRun(stdout.Bytes())
	r.Requests = model.seen()
	r.Stderr = stderr.String()
	if r.Exit < 0 {
		return r, fmt.Errorf("no summary frame (%v): %s", runErr, firstLine(r.Stderr))
	}
	return r, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// runCase runs c on t and returns "" when its check holds, else why not.
func runCase(ctx context.Context, t *tree, c Case, dir string) string {
	r, err := runScript(ctx, t, c.Config, c.Script, dir)
	if err != nil {
		return err.Error()
	}
	if err := c.Check(r); err != nil {
		return err.Error()
	}
	return ""
}

// fuzzResult counts a fuzzer's failing seeds on one tree, and keeps the
// first failure for the report.
type fuzzResult struct {
	Fail      int
	FirstSeed int
	First     string
	Script    string
}

// runFuzz runs seeds 0..seeds-1 of f on t, a few at a time.
func runFuzz(ctx context.Context, t *tree, f Fuzz, seeds int, dir string) fuzzResult {
	type outcome struct {
		why    string
		script string
	}
	results := make([]outcome, seeds)
	work := make(chan int)
	var wg sync.WaitGroup
	for range max(1, runtime.NumCPU()/2) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seed := range work {
				config, script := f.Gen(rand.New(rand.NewPCG(uint64(seed), 0)))
				o := outcome{script: describe(script)}
				r, err := runScript(ctx, t, config, script, filepath.Join(dir, fmt.Sprint(seed)))
				if err != nil {
					o.why = err.Error()
				} else if err := f.Check(config, script, r); err != nil {
					o.why = err.Error()
				}
				results[seed] = o
			}
		}()
	}
	for seed := range seeds {
		work <- seed
	}
	close(work)
	wg.Wait()
	res := fuzzResult{FirstSeed: -1}
	for seed, o := range results {
		if o.why == "" {
			continue
		}
		res.Fail++
		if res.FirstSeed < 0 {
			res.FirstSeed, res.First, res.Script = seed, o.why, o.script
		}
	}
	return res
}

// candidate is a tree to grade beside base and fix: the agent's diff for
// the task, applied at base.
type candidate struct {
	Label string
	Diff  string
}

// runSpec grades base, fix and each candidate against one task's spec, and
// writes a table to w.
func runSpec(ctx context.Context, tf *TaskFile, task Task, spec *Spec, cands []candidate, seeds int, out string, w io.Writer) error {
	work := filepath.Join(out, fmt.Sprintf("spec-%d", task.Issue))
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	var trees []*tree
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
	reportSpec(ctx, task.Issue, spec, trees, seeds, filepath.Join(work, "runs"), w)
	return nil
}

// reportSpec runs every case and fuzzer of spec on each tree, and writes
// the table.
func reportSpec(ctx context.Context, issue int, spec *Spec, trees []*tree, seeds int, runs string, w io.Writer) {
	fmt.Fprintf(w, "#%d spec: %d cases, %d fuzzers x %d seeds\n", issue, len(spec.Cases), len(spec.Fuzz), seeds)
	row := func(name, source string, cells []string) {
		line := fmt.Sprintf("  %-34s %-9s", name, source)
		for _, c := range cells {
			line += fmt.Sprintf(" %-9s", c)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	var labels []string
	for _, t := range trees {
		labels = append(labels, t.Label)
	}
	row("case", "source", labels)
	pass := make([]int, len(trees))
	var notes, fails []string
	mark := func(id, assumes string) string {
		if assumes == "" {
			return ""
		}
		notes = append(notes, fmt.Sprintf("  * %s assumes %s", id, assumes))
		return "*"
	}
	for _, c := range spec.Cases {
		src := c.Source.Kind + mark(c.ID, c.Assumes)
		var cells []string
		for i, t := range trees {
			why := runCase(ctx, t, c, filepath.Join(runs, t.Label, c.ID))
			if why == "" {
				pass[i]++
				cells = append(cells, "PASS")
				continue
			}
			cells = append(cells, "FAIL")
			fails = append(fails, fmt.Sprintf("  %s on %s: %s", c.ID, t.Label, why))
		}
		row(c.ID, src, cells)
	}
	var totals []string
	for i := range trees {
		totals = append(totals, fmt.Sprintf("%d/%d", pass[i], len(spec.Cases)))
	}
	row("total", "", totals)
	for _, f := range spec.Fuzz {
		src := "model" + mark("fuzz "+f.ID, f.Assumes)
		var cells []string
		for _, t := range trees {
			res := runFuzz(ctx, t, f, seeds, filepath.Join(runs, t.Label, "fuzz-"+f.ID))
			cells = append(cells, fmt.Sprintf("%d/%d", seeds-res.Fail, seeds))
			if res.Fail > 0 {
				fails = append(fails, fmt.Sprintf("  fuzz %s on %s: %d seeds fail; seed %d: %s\n      script: %s",
					f.ID, t.Label, res.Fail, res.FirstSeed, res.First, res.Script))
			}
		}
		row("fuzz "+f.ID, src, cells)
	}
	for _, n := range notes {
		fmt.Fprintln(w, n)
	}
	for _, f := range fails {
		fmt.Fprintln(w, f)
	}
	fmt.Fprintf(w, "  frames: %s\n", runs)
}
