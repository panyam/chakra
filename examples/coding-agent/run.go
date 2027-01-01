package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// options are the settings every task in a run shares.
type options struct {
	agentchat string
	active    string
	out       string
	timeout   time.Duration
	keep      bool
	// specGiven adds the spec's assumed names to the prompt.
	specGiven bool
	// saveRequests keeps each model call's exact request (#769).
	saveRequests bool
}

// result is one task's row in the report.
type result struct {
	Issue int `json:"issue"`

	// Tests is whether Test passed on the agent's change, before the
	// overlay. PRTests is whether it passed with the PR's tests copied in.
	Tests   bool `json:"tests"`
	PRTests bool `json:"prTests"`

	// Spec is the change's score on the issue's spec, or nil when the task
	// has none.
	Spec *specScore `json:"spec,omitempty"`

	// SpecGiven is whether the prompt had the spec's assumed names. Such a
	// score says how well the agent builds to an interface, so it prints
	// under another name and never adds to a score from the issue alone.
	SpecGiven bool `json:"specGiven,omitempty"`

	// RiskyAsks and OtherAsks count the approval prompts exec refused.
	// Nobody answers one in a headless run, so each would have been a
	// question to the user. A risky ask is about a shell command: one the
	// rules mark as destructive, or one they don't cover. Every other ask
	// is one the mission wants rare. AskMessages keeps each prompt's text.
	RiskyAsks   int      `json:"riskyAsks"`
	OtherAsks   int      `json:"otherAsks"`
	AskMessages []string `json:"-"`
	Added       int      `json:"added"`
	Removed     int      `json:"removed"`
	USD         *float64 `json:"usd"`
	ToolCalls   int      `json:"toolCalls"`
	ExitCode    int      `json:"exitCode"`
	// InTokens and OutTokens sum every model call's usage, so a run on an
	// unpriced connection can still be priced later.
	InTokens  int `json:"inTokens"`
	OutTokens int `json:"outTokens"`
	Duration  time.Duration
	// Steps is how many steps the main agent used. FirstEdit is the step of
	// its first call to a tool that changes a file, or 0 when it never made
	// one. Rereads counts read_file calls whose lines earlier reads of the
	// same path already covered. Reading the next range of a file is not a
	// re-read. The
	// three say where a run's steps went (#686).
	Steps     int `json:"steps"`
	FirstEdit int `json:"firstEdit"`
	Rereads   int `json:"rereads"`
	// Edits counts the main agent's edit_file and apply_patch calls, and
	// FailedEdits the ones the tool refused. EditChars is the text it wrote in
	// them: each edit's anchors and new text, or the patch (#609).
	Edits       int `json:"edits"`
	FailedEdits int `json:"failedEdits"`
	EditChars   int `json:"editChars"`
	// Tools counts every tool's calls, with why the refused ones failed.
	Tools toolCounts `json:"tools,omitempty"`
}

// editTools change a file.
var editTools = map[string]bool{"write_file": true, "edit_file": true, "apply_patch": true, "delete_file": true}

// prompt is what the agent reads: the issue, the names the issue leaves open
// when given has some, and how to finish.
func prompt(t Task, given []string) string {
	names := ""
	if len(given) > 0 {
		names = "The issue leaves some names open. Use these:\n\n- " + strings.Join(given, "\n- ") + "\n\n"
	}
	return fmt.Sprintf("Resolve this GitHub issue in the repository.\n\n# %s\n\n%s\n\n%s"+
		"Make the change, add or update tests for it, and run the tests for what you touched. Do not commit.",
		t.Title, t.Body, names)
}

// runTask replays one task: a worktree at Base, the agent in it through
// agentchat exec, then the grade. It keeps the transcript, the diff and both
// test logs under out/<issue>.
func runTask(ctx context.Context, tf *TaskFile, t Task, o options) (result, error) {
	res := result{Issue: t.Issue, SpecGiven: o.specGiven}
	var given []string
	if spec := t.spec(); o.specGiven && spec != nil {
		given = spec.assumptions()
	}
	dir := filepath.Join(o.out, strconv.Itoa(t.Issue))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	wt, err := checkout(tf.path(tf.Repo), filepath.Join(dir, "repo"), t.Base)
	if err != nil {
		return res, err
	}
	if !o.keep {
		defer os.RemoveAll(wt)
	}

	args := []string{"exec",
		"--config", tf.path(tf.Config),
		"--workspace", wt,
		"--workspace-config", tf.path(tf.Workspace),
		"--checkpoint-store", filepath.Join(dir, "checkpoints"),
		"--approve", "reversible-auto",
		"--json",
		"--prompt", prompt(t, given),
	}
	if o.active != "" {
		args = append(args, "--active", o.active)
	}
	if o.saveRequests {
		args = append(args, "--save-requests", filepath.Join(dir, "requests"))
	}
	transcript := filepath.Join(dir, "transcript.jsonl")
	start := time.Now()
	if err := runLogged(ctx, o.timeout, wt, transcript, filepath.Join(dir, "exec.stderr"), o.agentchat, args...); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return res, err
		}
	}
	res.Duration = time.Since(start)
	if err := readTranscript(transcript, &res); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, "asks.log"), []byte(strings.Join(res.AskMessages, "\n---\n")), 0o644); err != nil {
		return res, err
	}

	if _, err := run(wt, "git", "add", "-A"); err != nil {
		return res, err
	}
	diff, err := run(wt, "git", "diff", "--cached", "HEAD")
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.diff"), []byte(diff), 0o644); err != nil {
		return res, err
	}
	stat, err := run(wt, "git", "diff", "--cached", "--shortstat", "HEAD")
	if err != nil {
		return res, err
	}
	res.Added, res.Removed = parseShortstat(stat)

	res.Tests = runTest(ctx, o.timeout, wt, filepath.Join(dir, "tests.log"), t.Test) == nil
	if res.Spec, err = gradeSpec(ctx, t, wt, dir); err != nil {
		return res, err
	}
	if err := overlay(wt, t); err != nil {
		return res, err
	}
	res.PRTests = runTest(ctx, o.timeout, wt, filepath.Join(dir, "pr_tests.log"), t.Test) == nil
	return res, nil
}

// taskSignal is what -check found for one task: whether its PR tests fail
// at Base and pass at Fix, and what is wrong with its spec.
type taskSignal struct {
	PRFailsAtBase, PRPassesAtFix bool

	// HasSpec is whether the task has a spec, and Spec is what is wrong with
	// it, one line per problem.
	HasSpec bool
	Spec    []string
}

// ok reports whether the task can tell a fix from no fix. A task with a spec
// is judged on it alone, since the PR's tests may not compile against a fix
// that names its code differently.
func (s taskSignal) ok() bool {
	if s.HasSpec {
		return len(s.Spec) == 0
	}
	return s.PRFailsAtBase && s.PRPassesAtFix
}

// checkTask runs a task without the agent, at Base and then at Fix, to show
// the task can tell a fix from no fix.
func checkTask(ctx context.Context, tf *TaskFile, t Task, o options) (taskSignal, error) {
	var sig taskSignal
	dir := filepath.Join(o.out, "check", strconv.Itoa(t.Issue))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return sig, err
	}
	repo := tf.path(tf.Repo)
	wt, err := checkout(repo, filepath.Join(dir, "repo"), t.Base)
	if err != nil {
		return sig, err
	}
	defer os.RemoveAll(wt)

	if err := overlay(wt, t); err != nil {
		return sig, err
	}
	sig.PRFailsAtBase = runTest(ctx, o.timeout, wt, filepath.Join(dir, "base.log"), t.Test) != nil
	if _, err := run(wt, "git", "checkout", "--force", t.Fix); err != nil {
		return sig, err
	}
	sig.PRPassesAtFix = runTest(ctx, o.timeout, wt, filepath.Join(dir, "fix.log"), t.Test) == nil
	sig.HasSpec = t.spec() != nil
	if sig.Spec, err = checkSpec(ctx, repo, t, filepath.Join(dir, "spec")); err != nil {
		return sig, err
	}
	return sig, nil
}

// checkout makes a new repo at dir with one branch, work, at commit. It
// borrows repo's objects through git's alternates instead of copying them,
// and takes none of repo's refs. So the agent's git log, even with --all,
// stops at commit, and the fix commit is out of its reach. The driver can
// still check the fix's files out by hash.
func checkout(repo, dir, commit string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.RemoveAll(abs); err != nil {
		return "", err
	}
	objects, err := run(repo, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if _, err := run(filepath.Dir(abs), "git", "init", "-q", "-b", "work", abs); err != nil {
		return "", err
	}
	alt := filepath.Join(abs, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alt, []byte(filepath.Join(strings.TrimSpace(objects), "objects")+"\n"), 0o644); err != nil {
		return "", err
	}
	if _, err := run(abs, "git", "reset", "-q", "--hard", commit); err != nil {
		return "", err
	}
	return abs, nil
}

// overlay copies the PR's test files from Fix over the worktree.
func overlay(wt string, t Task) error {
	if len(t.TestFiles) == 0 {
		return nil
	}
	_, err := run(wt, "git", append([]string{"checkout", t.Fix, "--"}, t.TestFiles...)...)
	return err
}

func runTest(ctx context.Context, timeout time.Duration, wt, log string, argv []string) error {
	return runLogged(ctx, timeout, wt, log, log, argv[0], argv[1:]...)
}

// runLogged runs a command in dir with its output in files, and kills it
// after timeout.
func runLogged(ctx context.Context, timeout time.Duration, dir, stdout, stderr, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	outf, err := os.Create(stdout)
	if err != nil {
		return err
	}
	defer outf.Close()
	errf := outf
	if stderr != stdout {
		if errf, err = os.Create(stderr); err != nil {
			return err
		}
		defer errf.Close()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = outf, errf
	cmd.WaitDelay = 10 * time.Second
	ownGroup(cmd)
	return cmd.Run()
}

// readTranscript fills res from exec's JSON lines: the summary frame's
// totals, and one ask for each ask-denied frame.
func readTranscript(path string, res *result) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	sawSummary := false
	read := map[string]*lineSet{}
	res.Tools = toolCounts{}
	for sc.Scan() {
		var fr struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &fr) != nil {
			continue
		}
		switch fr.Kind {
		case "runner-event":
			var p struct {
				RunnerEvent struct {
					Kind     string `json:"kind"`
					Step     int    `json:"step"`
					ToolCall *struct {
						Name string `json:"name"`
						Args struct {
							Path      string `json:"path"`
							StartLine int    `json:"start_line"`
							EndLine   int    `json:"end_line"`
							Edits     any    `json:"edits"`
							Input     string `json:"input"`
						} `json:"args"`
					} `json:"toolCall"`
					ToolResult struct {
						IsError bool `json:"isError"`
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"toolResult"`
					Error  string `json:"error"`
					Reason string `json:"reason"`
				}
			}
			json.Unmarshal(fr.Payload, &p)
			ev := p.RunnerEvent
			// A run that hits the step limit has no TurnResult, so its
			// summary says 0 steps. The events still say how far it got.
			res.Steps = max(res.Steps, ev.Step)
			if ev.ToolCall != nil {
				text := ev.Error + ev.Reason
				for _, c := range ev.ToolResult.Content {
					text += c.Text
				}
				res.Tools.add(ev.Kind, ev.ToolCall.Name, text, ev.ToolResult.IsError)
			}
			if ev.Kind == "tool-end" && ev.ToolCall != nil && (ev.ToolCall.Name == "edit_file" || ev.ToolCall.Name == "apply_patch") {
				res.Edits++
				if ev.ToolResult.IsError {
					res.FailedEdits++
				}
				res.EditChars += textLen(ev.ToolCall.Args.Edits) + len(ev.ToolCall.Args.Input)
			}
			if ev.Kind != "tool-begin" || ev.ToolCall == nil {
				continue
			}
			switch name := ev.ToolCall.Name; {
			case editTools[name] && res.FirstEdit == 0:
				res.FirstEdit = ev.Step
			case name == "read_file":
				a := ev.ToolCall.Args
				seen := read[a.Path]
				if seen == nil {
					seen = &lineSet{}
					read[a.Path] = seen
				}
				if seen.add(a.StartLine, a.EndLine) {
					res.Rereads++
				}
			}
		case "ask-denied":
			var a struct {
				Message string `json:"message"`
			}
			json.Unmarshal(fr.Payload, &a)
			res.AskMessages = append(res.AskMessages, a.Message)
			if riskyAsk(a.Message) {
				res.RiskyAsks++
			} else {
				res.OtherAsks++
			}
		case "summary":
			var s struct {
				ToolCalls int      `json:"toolCalls"`
				Steps     int      `json:"steps"`
				USD       *float64 `json:"usd"`
				ExitCode  int      `json:"exitCode"`
				Usage     struct {
					InputTokens  int `json:"inputTokens"`
					OutputTokens int `json:"outputTokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(fr.Payload, &s); err != nil {
				return err
			}
			res.ToolCalls, res.USD, res.ExitCode = s.ToolCalls, s.USD, s.ExitCode
			res.Steps = max(res.Steps, s.Steps)
			res.InTokens, res.OutTokens = s.Usage.InputTokens, s.Usage.OutputTokens
			sawSummary = true
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !sawSummary {
		return fmt.Errorf("%s has no summary frame; see exec.stderr beside it", path)
	}
	return nil
}

// textLen adds up the strings in a decoded JSON value, without its keys.
func textLen(v any) int {
	n := 0
	switch v := v.(type) {
	case string:
		n = len(v)
	case []any:
		for _, e := range v {
			n += textLen(e)
		}
	case map[string]any:
		for _, e := range v {
			n += textLen(e)
		}
	}
	return n
}

// riskyAsk reports whether an approval prompt is about a shell command.
// The shell tool's prompts start "Run in the" or "Run OUTSIDE the". When
// the shell can't read the call's arguments, such as a command sent as a
// string instead of an array, the gate's generic prompt asks instead.
func riskyAsk(message string) bool {
	return strings.HasPrefix(message, "Run in the ") || strings.HasPrefix(message, "Run OUTSIDE the ") ||
		strings.HasPrefix(message, `Allow tool call "shell" `)
}

var shortstatRE = regexp.MustCompile(`(\d+) (insertion|deletion)`)

func parseShortstat(s string) (added, removed int) {
	for _, m := range shortstatRE.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "insertion" {
			added = n
		} else {
			removed = n
		}
	}
	return added, removed
}

func (r result) line() string {
	usd := "$?"
	if r.USD != nil {
		usd = fmt.Sprintf("$%.2f", *r.USD)
	}
	firstEdit := "-"
	if r.FirstEdit > 0 {
		firstEdit = fmt.Sprint(r.FirstEdit)
	}
	return fmt.Sprintf("#%-4d %s=%s tests=%s pr_tests=%s risky_asks=%d other_asks=%d diff=+%d/-%d tools=%d steps=%d first_edit=%s rereads=%d exit=%d tokens=%d/%d edits=%d/%d edit_chars=%d %s %s",
		r.Issue, specField(r.SpecGiven), r.Spec, passFail(r.Tests), passFail(r.PRTests), r.RiskyAsks, r.OtherAsks, r.Added, r.Removed,
		r.ToolCalls, r.Steps, firstEdit, r.Rereads, r.ExitCode, r.InTokens, r.OutTokens, r.Edits-r.FailedEdits, r.Edits, r.EditChars, usd, r.Duration.Round(time.Second))
}

// specField is the score's name in the report.
func specField(given bool) string {
	if given {
		return "spec_given"
	}
	return "spec"
}

func passFail(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

// total sums a run's rows into its last line.
func total(rs []result) string {
	var tests, prTests, edited int
	var spec specScore
	var usd float64
	var dur time.Duration
	asks := make([]int, 0, len(rs))
	for _, r := range rs {
		if r.Tests {
			tests++
		}
		if r.PRTests {
			prTests++
		}
		if r.Spec != nil {
			spec.Pass += r.Spec.Pass
			spec.Total += r.Spec.Total
			spec.Assumed += r.Spec.Assumed
		}
		if r.USD != nil {
			usd += *r.USD
		}
		dur += r.Duration
		asks = append(asks, r.OtherAsks)
		if r.FirstEdit > 0 {
			edited++
		}
	}
	return fmt.Sprintf("total tasks=%d %s=%s tests=%d/%d pr_tests=%d/%d edited=%d/%d median_other_asks=%d $%.2f %s",
		len(rs), specField(len(rs) > 0 && rs[0].SpecGiven), &spec, tests, len(rs), prTests, len(rs), edited, len(rs), median(asks), usd, dur.Round(time.Second))
}

func median(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[len(s)/2]
}

// lineSet is the lines of one file an agent has read, as closed ranges. A
// zero start means line 1, and a zero end means the end of the file.
type lineSet struct{ ranges [][2]int }

// add records the range start..end, and reports whether earlier ranges
// already covered all of it.
func (l *lineSet) add(start, end int) bool {
	if start < 1 {
		start = 1
	}
	if end < 1 {
		end = math.MaxInt
	}
	covered := l.covers(start, end)
	l.ranges = append(l.ranges, [2]int{start, end})
	return covered
}

func (l *lineSet) covers(start, end int) bool {
	rs := slices.Clone(l.ranges)
	slices.SortFunc(rs, func(a, b [2]int) int { return a[0] - b[0] })
	next := start
	for _, r := range rs {
		if r[0] > next {
			break
		}
		if r[1] >= end {
			return true
		}
		next = max(next, r[1]+1)
	}
	return false
}
