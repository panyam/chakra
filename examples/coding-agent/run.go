package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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
	// agent is who works on the task.
	agent     agent
	agentchat string
	// preset is agentchat's --preset.
	preset string
	// buildCache is a Go build cache for Codex and Claude Code. An agent can
	// empty it without breaking the builds that use the user's own cache.
	buildCache string
	// modCache is the user's Go module cache, which they only read.
	modCache string
	active   string
	out      string
	timeout  time.Duration
	keep     bool
	// specGiven adds the spec's assumed names to the prompt.
	specGiven bool
	// saveRequests keeps each model call's exact request (#769).
	saveRequests bool
}

// result is one task's row in the report.
type result struct {
	// Repo is the Name of the task file, and empty for chakra.
	Repo  string `json:"repo,omitempty"`
	Issue int    `json:"issue"`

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
	// Compactions counts the times a summary replaced the older messages, and
	// LostRereads the re-reads after the first one. By then the agent may no
	// longer have the text it read (#699).
	Compactions int `json:"compactions"`
	LostRereads int `json:"lostRereads"`
	// Edits counts the main agent's edit_file and apply_patch calls, and
	// FailedEdits the ones the tool refused. EditChars is the text it wrote in
	// them: each edit's anchors and new text, or the patch (#609).
	Edits       int `json:"edits"`
	FailedEdits int `json:"failedEdits"`
	EditChars   int `json:"editChars"`
	// EditCall is which of the agent's tool calls first changed a file, or 0
	// for none. Agents count steps differently, and some don't count them, so
	// this is what compares two agents.
	EditCall int `json:"editCall"`
	// Outside counts calls that looked where the fix may be: another checkout
	// of the repo, a released copy of it, or GitHub. A person reads them in
	// outside.log before trusting the score.
	Outside      int      `json:"outside"`
	OutsideCalls []string `json:"-"`
	// HandEdit says what became of the task's HandEdit: "kept", "lost" or
	// "unmade". It is empty for a task without one.
	HandEdit string `json:"handEdit,omitempty"`
	// Unreported lists the line's fields that the agent's transcript doesn't
	// have. They print as "-".
	Unreported []string `json:"unreported,omitempty"`

	// Tools counts every tool's calls, with why the refused ones failed.
	Tools toolCounts `json:"tools,omitempty"`

	// Practices counts the answers that each practice sent back, by its name.
	// PracticeSteps is how many steps came after the first one, so it is what
	// the practices added. Unverified has what the run's answer was accepted
	// without (#694).
	Practices     map[string]int `json:"practices,omitempty"`
	PracticeSteps int            `json:"practiceSteps,omitempty"`
	Unverified    []string       `json:"unverified,omitempty"`

	lookout lookout
}

// practiceFields is what the line says about practices, and empty for a run
// that none of them touched.
func (r result) practiceFields() string {
	if len(r.Practices)+len(r.Unverified) == 0 {
		return ""
	}
	var back []string
	for _, n := range slices.Sorted(maps.Keys(r.Practices)) {
		back = append(back, fmt.Sprintf("%s:%d", n, r.Practices[n]))
	}
	return fmt.Sprintf(" sent_back=%s practice_steps=%d unverified=%d", cmp.Or(strings.Join(back, ","), "0"), r.PracticeSteps, len(r.Unverified))
}

// call counts one tool call of the main agent. edits says it changes a file,
// and text is what the agent passed.
func (r *result) call(n int, edits bool, text string) {
	if edits && r.EditCall == 0 {
		r.EditCall = n
	}
	r.look(text)
}

// look records text when it looks where the fix may be.
func (r *result) look(text string) {
	if r.lookout.sees(text) {
		r.Outside++
		r.OutsideCalls = append(r.OutsideCalls, text)
	}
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

// runTask replays one task: a worktree at Base, the agent in it, then
// the grade. It keeps the transcript, the diff and both
// test logs under out/<id>.
func runTask(ctx context.Context, tf *TaskFile, t Task, o options) (result, error) {
	res := result{Repo: t.repo, Issue: t.Issue, SpecGiven: o.specGiven}
	var given []string
	if spec := t.spec(); o.specGiven && spec != nil {
		given = spec.assumptions()
	}
	dir := filepath.Join(o.out, t.id())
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

	if err := tf.setup(wt); err != nil {
		return res, err
	}
	if res.lookout, err = newLookout(tf.path(tf.Repo), wt); err != nil {
		return res, err
	}
	transcript := filepath.Join(dir, "transcript.jsonl")
	argv, env, err := o.agent.command(agentRun{tasks: tf, tree: wt, dir: dir, prompt: prompt(t, given), options: o})
	if err != nil {
		return res, err
	}
	editCtx, stopEdit := context.WithCancel(ctx)
	defer stopEdit()
	edited := make(chan bool, 1)
	if t.HandEdit != nil {
		// A rerun into the same -out has the last run's transcript there.
		if err := os.RemoveAll(transcript); err != nil {
			return res, err
		}
		go func() { edited <- t.HandEdit.make(editCtx, wt, transcript) }()
	}
	start := time.Now()
	if err := runLogged(ctx, o.timeout, wt, env, transcript, filepath.Join(dir, "exec.stderr"), argv[0], argv[1:]...); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return res, err
		}
		res.ExitCode = ee.ExitCode()
	}
	res.Duration = time.Since(start)
	if t.HandEdit != nil {
		stopEdit()
		res.HandEdit = t.HandEdit.outcome(<-edited, wt)
	}
	if err := o.agent.read(transcript, &res); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, "asks.log"), []byte(strings.Join(res.AskMessages, "\n---\n")), 0o644); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(dir, "outside.log"), []byte(strings.Join(res.OutsideCalls, "\n---\n")), 0o644); err != nil {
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
	dir := filepath.Join(o.out, "check", t.id())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return sig, err
	}
	wt, err := checkout(tf.path(tf.Repo), filepath.Join(dir, "repo"), t.Base)
	if err != nil {
		return sig, err
	}
	defer os.RemoveAll(wt)

	if err := tf.setup(wt); err != nil {
		return sig, err
	}
	if err := overlay(wt, t); err != nil {
		return sig, err
	}
	sig.PRFailsAtBase = runTest(ctx, o.timeout, wt, filepath.Join(dir, "base.log"), t.Test) != nil
	if _, err := run(wt, "git", "checkout", "--force", t.Fix); err != nil {
		return sig, err
	}
	// The fix may have other packages than base.
	if err := tf.setup(wt); err != nil {
		return sig, err
	}
	sig.PRPassesAtFix = runTest(ctx, o.timeout, wt, filepath.Join(dir, "fix.log"), t.Test) == nil
	sig.HasSpec = t.spec() != nil
	if sig.Spec, err = checkSpec(ctx, tf, t, filepath.Join(dir, "spec")); err != nil {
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
	return runLogged(ctx, timeout, wt, nil, log, log, argv[0], argv[1:]...)
}

// runLogged runs a command in dir with its output in files, and kills it
// after timeout. A nil env is this process's own.
func runLogged(ctx context.Context, timeout time.Duration, dir string, env []string, stdout, stderr, name string, args ...string) error {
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
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = outf, errf
	cmd.WaitDelay = 10 * time.Second
	ownGroup(cmd)
	return cmd.Run()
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
	hand := ""
	if r.HandEdit != "" {
		hand = " hand_edit=" + r.HandEdit
	}
	return fmt.Sprintf("%-5s %s=%s tests=%s pr_tests=%s risky_asks=%s other_asks=%s diff=+%d/-%d tools=%d steps=%s first_edit=%s rereads=%s compactions=%s lost_rereads=%s exit=%d tokens=%d/%d edits=%d/%d edit_chars=%s edit_call=%s outside=%d%s%s %s %s",
		taskLabel(r.Repo, r.Issue), specField(r.SpecGiven), r.Spec, passFail(r.Tests), passFail(r.PRTests), r.field("risky_asks", r.RiskyAsks), r.field("other_asks", r.OtherAsks), r.Added, r.Removed,
		r.ToolCalls, r.field("steps", r.Steps), orDash(r.FirstEdit), r.field("rereads", r.Rereads), r.field("compactions", r.Compactions), r.field("lost_rereads", r.LostRereads), r.ExitCode, r.InTokens, r.OutTokens, r.Edits-r.FailedEdits, r.Edits,
		r.field("edit_chars", r.EditChars), orDash(r.EditCall), r.Outside, r.practiceFields(), hand, usd, r.Duration.Round(time.Second))
}

// field prints a count, or "-" when the agent doesn't report it.
func (r result) field(name string, n int) string {
	if slices.Contains(r.Unreported, name) {
		return "-"
	}
	return fmt.Sprint(n)
}

func orDash(n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprint(n)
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
		if !slices.Contains(r.Unreported, "other_asks") {
			asks = append(asks, r.OtherAsks)
		}
		if r.EditCall > 0 {
			edited++
		}
	}
	medianAsks := "-"
	if len(asks) > 0 {
		medianAsks = fmt.Sprint(median(asks))
	}
	return fmt.Sprintf("total tasks=%d %s=%s tests=%d/%d pr_tests=%d/%d edited=%d/%d median_other_asks=%s $%.2f %s",
		len(rs), specField(len(rs) > 0 && rs[0].SpecGiven), &spec, tests, len(rs), prTests, len(rs), edited, len(rs), medianAsks, usd, dur.Round(time.Second))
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
