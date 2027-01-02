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
	"slices"
	"strings"
	"sync"
	"time"
)

// A spec describes a task's behavior from its issue, in Go. Most cases run
// agentchat headless against a scripted model and an MCP server, and their
// Check reads the JSON frames agentchat prints. The others run another program
// of the tree, through a Lab. Nothing here imports the
// agent's code, so the PR's fix, the agent's change and the base commit are
// graded the same way, whatever they name their types.

// Spec is one task's cases and fuzzers.
type Spec struct {
	Issue int
	Cases []Case
	Fuzz  []Fuzz

	// Changes lists the fields the issue asks to change, such as
	// "sub-agent-event payload.ToolSource". The frame diff leaves them out.
	Changes []string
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
// can fail such a case for the name alone, so the report marks it. With
// -spec-given the agent reads the text, so it has to make sense beside the
// issue and nothing else.
type Case struct {
	ID      string
	Source  Source
	Assumes string
	Config  string

	// Alt holds other configs that say the same thing. The case passes when
	// Check holds on Config or on any of these. Use it when the issue asks
	// for a setting and doesn't give its key.
	Alt []string

	Script []SpecReply

	// Stdin, when set, runs agentchat's plain REPL on these lines in place
	// of exec, so a case can type slash commands between turns. The run has
	// no frames then. Its Check reads Requests, MCP and Output.
	Stdin string

	Args  []string          // more agentchat flags
	Env   []string          // more NAME=value pairs
	Files map[string]string // files to write in the run's directory first
	Tools []SpecTool        // tools the MCP server lists beside echo

	Check func(Run) error

	// Do, when set, replaces all of the above from Config down. The case
	// builds and runs what it needs through the Lab, and returns why the
	// tree fails it.
	Do func(*Lab) error

	// Changed says how later work changed this behavior on purpose. Such a
	// case still grades the task's own trees, and the test that runs every
	// spec on this checkout skips it.
	Changed string
}

// SpecTool is a tool the stub MCP server lists. It returns Result.
type SpecTool struct {
	Name     string
	Result   string
	ReadOnly bool
}

// input is what one agentchat run needs. In its strings, {dir} is the run's
// directory and {mcp} is the stub MCP server's URL.
type input struct {
	Config string
	Script []SpecReply
	Stdin  string
	Args   []string
	Env    []string
	Files  map[string]string
	Tools  []SpecTool
}

// workspaceArgs gives agentchat the folder ws in the run's directory, with
// ws.json as its workspace file. A case that uses them writes both in Files.
var workspaceArgs = []string{"--workspace", "{dir}/ws", "--workspace-config", "{dir}/ws.json"}

func (c Case) input(config string) input {
	return input{Config: config, Script: c.Script, Stdin: c.Stdin, Args: c.Args, Env: c.Env, Files: c.Files, Tools: c.Tools}
}

// Fuzz generates an input from a seed, runs it, and checks the run against
// a reference model. A failing seed replays its input.
type Fuzz struct {
	ID      string
	Assumes string
	Gen     func(*rand.Rand) input
	Check   func(input, Run) error

	// Do, when set, replaces Gen and Check. It makes up its steps as it
	// goes, and returns them with why the tree fails them.
	Do func(*Lab, *rand.Rand) (steps string, err error)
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

// describe says what the run was given: its config, its REPL lines and its
// script.
func (in input) describe() string {
	s := describe(in.Script)
	if in.Stdin != "" {
		s = fmt.Sprintf("%q, model: %s", strings.Split(strings.TrimSpace(in.Stdin), "\n"), s)
	}
	if in.Config != "" {
		s = strings.Join(strings.Fields(in.Config), " ") + ", " + s
	}
	if len(in.Env) > 0 {
		s = strings.Join(in.Env, " ") + ", " + s
	}
	return s
}

// Run is what one case produced: agentchat's frames, decoded, and what the
// model was sent.
type Run struct {
	Events   []RunEvent
	Requests []modelRequest
	MCP      []MCPRequest // what the stub MCP server received
	Exit     int
	Stdout   string
	Stderr   string
	Dir      string // the run's directory
}

// Output is everything agentchat printed.
func (r Run) Output() string { return r.Stdout + r.Stderr }

// LastResult is the text of the last tool result in the model's final
// request, or "" when it has none.
func (r Run) LastResult() string {
	if len(r.Requests) == 0 {
		return ""
	}
	res := r.Requests[len(r.Requests)-1].ToolResults
	if len(res) == 0 {
		return ""
	}
	return res[len(res)-1]
}

// Exists reports whether the run's directory has a file called name.
func (r Run) Exists(name string) bool {
	_, err := os.Stat(filepath.Join(r.Dir, name))
	return err == nil
}

// Sent returns the MCP server's tools/call requests for tool. A call that a
// gate refused, or a tool the host hides, never gets there.
func (r Run) Sent(tool string) []MCPRequest {
	var out []MCPRequest
	for _, m := range r.MCP {
		if m.Method == "tools/call" && m.Tool == tool {
			out = append(out, m)
		}
	}
	return out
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

// prepareTree extracts commit from tf's repo into dir, applies diff when
// given, and runs the repo's setup. The tree's binaries go in dir's sibling <label>-bin.
func prepareTree(ctx context.Context, tf *TaskFile, commit, diff, dir, label string) (*tree, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	archive := exec.CommandContext(ctx, "git", "-C", tf.path(tf.Repo), "archive", commit)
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
	if err := tf.setup(dir); err != nil {
		return nil, err
	}
	return newTree(dir, filepath.Join(filepath.Dir(dir), label+"-bin"), label)
}

// assumptions lists what spec's cases and fuzzers assume, each once.
func (s *Spec) assumptions() []string {
	var out []string
	add := func(a string) {
		if a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, c := range s.Cases {
		add(c.Assumes)
	}
	for _, f := range s.Fuzz {
		add(f.Assumes)
	}
	return out
}

// specScore is how many of a spec's cases passed on one tree. Assumed counts
// the cases that need a name the issue doesn't give.
type specScore struct {
	Pass    int `json:"pass"`
	Total   int `json:"total"`
	Assumed int `json:"assumed"`
}

// String is "8/10 (1 assumed)", or "-" when no spec ran.
func (s *specScore) String() string {
	if s == nil || s.Total == 0 {
		return "-"
	}
	out := fmt.Sprintf("%d/%d", s.Pass, s.Total)
	if s.Assumed > 0 {
		out += fmt.Sprintf(" (%d assumed)", s.Assumed)
	}
	return out
}

// gradeSpec runs task's spec on the source tree at wt, and keeps the report
// in dir/spec.log. It returns nil when the task has no spec. A case whose
// program doesn't build fails.
func gradeSpec(ctx context.Context, task Task, wt, dir string) (*specScore, error) {
	spec := task.spec()
	if spec == nil {
		return nil, nil
	}
	work := filepath.Join(dir, "spec")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	log, err := os.Create(filepath.Join(dir, "spec.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	score := &specScore{Total: len(spec.Cases)}
	for _, c := range spec.Cases {
		if c.Assumes != "" {
			score.Assumed++
		}
	}
	t, err := newTree(wt, filepath.Join(work, "bin"), "agent")
	if err != nil {
		return nil, err
	}
	for _, why := range reportSpec(ctx, task.label(), spec, []*tree{t}, gradeSeeds, filepath.Join(work, "runs"), log) {
		if why[0] == "" {
			score.Pass++
		}
	}
	return score, nil
}

// gradeSeeds is how many seeds each fuzzer runs when the exercise grades a
// task. The score doesn't count fuzzers, and spec.log has their results.
const gradeSeeds = 10

// checkSpec grades base and fix, and returns what is wrong with the spec. An
// issue case has to fail at base and pass at fix, since one that passes at
// base can't tell a fix from no fix. A guard has to pass at both.
func checkSpec(ctx context.Context, tf *TaskFile, t Task, dir string) ([]string, error) {
	spec := t.spec()
	if spec == nil {
		return nil, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	base, err := prepareTree(ctx, tf, t.Base, "", filepath.Join(dir, "trees", "base"), "base")
	if err != nil {
		return nil, err
	}
	fix, err := prepareTree(ctx, tf, t.Fix, "", filepath.Join(dir, "trees", "fix"), "fix")
	if err != nil {
		return nil, err
	}
	return specProblems(spec.Cases, runCases(ctx, spec.Cases, []*tree{base, fix}, filepath.Join(dir, "runs"))), nil
}

// specProblems reads whys, which holds each case's answer at base and then
// at fix.
func specProblems(cases []Case, whys [][]string) []string {
	var bad []string
	for i, c := range cases {
		base, fix := whys[i][0], whys[i][1]
		if fix != "" {
			bad = append(bad, fmt.Sprintf("%s fails at fix: %s", c.ID, fix))
		}
		switch {
		case c.Source.Kind == "issue" && base == "":
			bad = append(bad, fmt.Sprintf("%s quotes the issue, and passes at base", c.ID))
		case c.Source.Kind == "guard" && base != "":
			bad = append(bad, fmt.Sprintf("%s is a guard, and fails at base: %s", c.ID, base))
		}
	}
	return bad
}

// runScript runs one input on one tree in dir, which it empties first. It
// leaves the config, frames, requests and stderr there.
func runScript(ctx context.Context, t *tree, in input, dir string) (Run, error) {
	agentchat, err := t.agentchat()
	if err != nil {
		return Run{}, err
	}
	// A session store left by an earlier run would change this one.
	if err := os.RemoveAll(dir); err != nil {
		return Run{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Run{}, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return Run{}, err
	}
	// A temp directory on macOS is behind a symlink, and a workspace root
	// is compared by its real path.
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return Run{}, err
	}
	mcp := specMCPServer(in.Tools)
	defer mcp.Close()
	fill := strings.NewReplacer("{dir}", dir, "{mcp}", mcp.URL+"/mcp").Replace

	script := make([]SpecReply, len(in.Script))
	for i, rep := range in.Script {
		script[i] = SpecReply{Text: fill(rep.Text)}
		for _, c := range rep.Calls {
			c.Args = fill(c.Args)
			script[i].Calls = append(script[i].Calls, c)
		}
	}
	model := scriptedModel(script)
	defer model.Close()

	cfg := map[string]any{
		"maxSteps": 20,
		"connections": map[string]any{"active": "stub", "connections": map[string]any{
			"stub": map[string]any{"baseUrl": model.URL, "model": "stub"},
		}},
		"servers": []any{map[string]any{"id": "test", "url": mcp.URL + "/mcp"}},
	}
	if in.Config != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(fill(in.Config)), &extra); err != nil {
			return Run{}, fmt.Errorf("config: %w", err)
		}
		for k, v := range extra {
			cfg[k] = v
		}
	}
	cfgPath := filepath.Join(dir, "config.json")
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		return Run{}, err
	}
	for name, body := range in.Files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return Run{}, err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return Run{}, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	args := []string{"exec", "--config", cfgPath, "-p", "go", "--json", "--approve", "allow"}
	if in.Stdin != "" {
		args = []string{"--config", cfgPath, "--ui", "plain", "--no-color"}
	}
	for _, a := range in.Args {
		args = append(args, fill(a))
	}
	cmd := exec.CommandContext(ctx, agentchat, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), in.Env...)
	cmd.Stdin = strings.NewReader(fill(in.Stdin))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	os.WriteFile(filepath.Join(dir, "frames.jsonl"), stdout.Bytes(), 0o644)
	os.WriteFile(filepath.Join(dir, "stderr.log"), stderr.Bytes(), 0o644)
	writeLines(filepath.Join(dir, "requests.jsonl"), model.seen())
	writeLines(filepath.Join(dir, "mcp.jsonl"), mcp.seen())

	r := decodeRun(stdout.Bytes())
	r.Requests, r.MCP = model.seen(), mcp.seen()
	r.Stdout, r.Stderr, r.Dir = stdout.String(), stderr.String(), dir
	if in.Stdin != "" {
		if cmd.ProcessState == nil || ctx.Err() != nil {
			return r, fmt.Errorf("agentchat didn't finish: %v", runErr)
		}
		r.Exit = cmd.ProcessState.ExitCode()
		return r, nil
	}
	if r.Exit < 0 {
		return r, fmt.Errorf("no summary frame (%v): %s", runErr, firstLine(r.Stderr))
	}
	return r, nil
}

func writeLines[T any](path string, vs []T) {
	var b bytes.Buffer
	for _, v := range vs {
		line, _ := json.Marshal(v)
		b.Write(append(line, '\n'))
	}
	os.WriteFile(path, b.Bytes(), 0o644)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// runCase runs c on t and returns "" when its check holds on any of its
// configs, else why the first one failed.
func runCase(ctx context.Context, t *tree, c Case, dir string) string {
	if c.Do != nil {
		return runDo(ctx, t, c.Do, dir)
	}
	try := func(config, dir string) string {
		r, err := runScript(ctx, t, c.input(config), dir)
		if err == nil && c.Check != nil {
			err = c.Check(r)
		}
		if err != nil {
			return err.Error()
		}
		return ""
	}
	why := try(c.Config, dir)
	for i, alt := range c.Alt {
		if why == "" {
			break
		}
		if try(alt, filepath.Join(dir, fmt.Sprintf("alt-%d", i+1))) == "" {
			why = ""
		}
	}
	return why
}

// labTimeout is how long a case's Do can take, with the builds it asks for.
const labTimeout = 5 * time.Minute

func runDo(ctx context.Context, t *tree, do func(*Lab) error, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, labTimeout)
	defer cancel()
	l, err := newLab(ctx, t, dir)
	if err != nil {
		return err.Error()
	}
	defer l.close()
	if err := do(l); err != nil {
		return err.Error()
	}
	return ""
}

// runCases runs every case on every tree, a few at a time. whys[c][t] is
// runCase's answer for case c on tree t. Each run has its own directory,
// model and server, so runs don't affect each other.
func runCases(ctx context.Context, cases []Case, trees []*tree, runs string) (whys [][]string) {
	whys = make([][]string, len(cases))
	slots := make(chan struct{}, max(1, runtime.NumCPU()/2))
	var wg sync.WaitGroup
	for c := range cases {
		whys[c] = make([]string, len(trees))
		for t := range trees {
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				whys[c][t] = runCase(ctx, trees[t], cases[c], filepath.Join(runs, trees[t].Label, cases[c].ID))
			}()
		}
	}
	wg.Wait()
	return whys
}

// runSeed runs one seed of f on t in dir. It returns what the seed made up,
// and why the tree fails it, or "".
func runSeed(ctx context.Context, t *tree, f Fuzz, seed int, dir string) (what, why string) {
	rng := rand.New(rand.NewPCG(uint64(seed), 0))
	if f.Do != nil {
		why = runDo(ctx, t, func(l *Lab) (err error) {
			what, err = f.Do(l, rng)
			return err
		}, dir)
		return what, why
	}
	in := f.Gen(rng)
	r, err := runScript(ctx, t, in, dir)
	if err == nil {
		err = f.Check(in, r)
	}
	if err != nil {
		why = err.Error()
	}
	return in.describe(), why
}

// fuzzResult counts a fuzzer's failing seeds on one tree, and keeps the
// first failure for the report.
type fuzzResult struct {
	Fail      int
	FirstSeed int
	First     string
	Input     string
}

// runFuzz runs seeds 0..seeds-1 of f on t, a few at a time.
func runFuzz(ctx context.Context, t *tree, f Fuzz, seeds int, dir string) fuzzResult {
	type outcome struct{ why, input string }
	results := make([]outcome, seeds)
	work := make(chan int)
	var wg sync.WaitGroup
	for range max(1, runtime.NumCPU()/2) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seed := range work {
				results[seed].input, results[seed].why = runSeed(ctx, t, f, seed, filepath.Join(dir, fmt.Sprint(seed)))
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
			res.FirstSeed, res.First, res.Input = seed, o.why, o.input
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

// specOptions are -spec's settings: the seeds each fuzzer runs, and how many
// mutants of the fix to try. 0 mutants skips them, and -1 tries them all.
type specOptions struct{ seeds, mutants int }

// runSpec grades base, fix and each candidate against one task's spec, and
// writes a table to w.
func runSpec(ctx context.Context, tf *TaskFile, task Task, spec *Spec, cands []candidate, o specOptions, out string, w io.Writer) error {
	work := filepath.Join(out, "spec-"+task.id())
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	var trees []*tree
	add := func(commit, diff, label string) error {
		t, err := prepareTree(ctx, tf, commit, diff, filepath.Join(work, "trees", label), label)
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
			fmt.Fprintf(w, "%s %s: %v\n", task.label(), c.Label, err)
		}
	}
	runs := filepath.Join(work, "runs")
	whys := reportSpec(ctx, task.label(), spec, trees, o.seeds, runs, w)
	// The frames and the scenarios are agentchat's, and only chakra has one.
	if tf.Name == "" {
		if err := reportFrames(ctx, spec, whys, trees, runs, w); err != nil {
			return err
		}
	}
	if o.mutants == 0 {
		return nil
	}
	return reportMutants(ctx, tf, task, spec, o.mutants, filepath.Join(work, "mutants"), w)
}

// tableRow writes one row of a spec's table, with a cell for each tree.
func tableRow(w io.Writer, name, source string, cells []string) {
	line := fmt.Sprintf("  %-34s %-9s", name, source)
	for _, c := range cells {
		line += fmt.Sprintf(" %-9s", c)
	}
	fmt.Fprintln(w, strings.TrimRight(line, " "))
}

// reportSpec runs every case and fuzzer of spec on each tree, and writes
// the table. It returns runCases' answers.
func reportSpec(ctx context.Context, label string, spec *Spec, trees []*tree, seeds int, runs string, w io.Writer) [][]string {
	fmt.Fprintf(w, "%s spec: %d cases, %d fuzzers x %d seeds\n", label, len(spec.Cases), len(spec.Fuzz), seeds)
	row := func(name, source string, cells []string) { tableRow(w, name, source, cells) }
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
	whys := runCases(ctx, spec.Cases, trees, runs)
	for ci, c := range spec.Cases {
		src := c.Source.Kind + mark(c.ID, c.Assumes)
		var cells []string
		for i, t := range trees {
			why := whys[ci][i]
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
				fails = append(fails, fmt.Sprintf("  fuzz %s on %s: %d seeds fail; seed %d: %s\n      input: %s",
					f.ID, t.Label, res.Fail, res.FirstSeed, res.First, res.Input))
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
	return whys
}
