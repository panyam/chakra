package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
}

// result is one task's row in the report.
type result struct {
	Issue int `json:"issue"`

	// Tests is whether Test passed on the agent's change, before the
	// overlay. PRTests is whether it passed with the PR's tests copied in.
	Tests   bool `json:"tests"`
	PRTests bool `json:"prTests"`

	// Checks holds each behavior check's outcome, in the task's order.
	Checks []checkOutcome `json:"checks"`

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
}

type checkOutcome struct {
	Name string `json:"name"`
	Pass bool   `json:"pass"`
}

// prompt is what the agent reads: the issue, and how to finish.
func prompt(t Task) string {
	return fmt.Sprintf("Resolve this GitHub issue in the repository.\n\n# %s\n\n%s\n\n"+
		"Make the change, add or update tests for it, and run the tests for what you touched. Do not commit.",
		t.Title, t.Body)
}

// runTask replays one task: a worktree at Base, the agent in it through
// agentchat exec, then the grade. It keeps the transcript, the diff and both
// test logs under out/<issue>.
func runTask(ctx context.Context, tf *TaskFile, t Task, o options) (result, error) {
	res := result{Issue: t.Issue}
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
		"--prompt", prompt(t),
	}
	if o.active != "" {
		args = append(args, "--active", o.active)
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
	if res.Checks, err = runChecks(ctx, tf, t, o, wt, filepath.Join(dir, "checks")); err != nil {
		return res, err
	}
	if err := overlay(wt, t); err != nil {
		return res, err
	}
	res.PRTests = runTest(ctx, o.timeout, wt, filepath.Join(dir, "pr_tests.log"), t.Test) == nil
	return res, nil
}

// runChecks copies the task's check files into wt, runs each check with its
// log in dir, then removes the files, so the PR's tests can't collide with
// them.
func runChecks(ctx context.Context, tf *TaskFile, t Task, o options, wt, dir string) ([]checkOutcome, error) {
	if len(t.Checks) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var placed []string
	defer func() {
		for _, p := range placed {
			os.Remove(p)
		}
	}()
	for src, dest := range t.CheckFiles {
		b, err := os.ReadFile(tf.path(src))
		if err != nil {
			return nil, err
		}
		p := filepath.Join(wt, dest)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return nil, err
		}
		placed = append(placed, p)
	}
	out := make([]checkOutcome, 0, len(t.Checks))
	for _, c := range t.Checks {
		err := runTest(ctx, o.timeout, wt, filepath.Join(dir, c.Name+".log"), c.Test)
		out = append(out, checkOutcome{Name: c.Name, Pass: err == nil})
	}
	return out, nil
}

// taskSignal is what -check found for one task: whether its PR tests and
// each of its behavior checks fail at Base and pass at Fix.
type taskSignal struct {
	PRFailsAtBase, PRPassesAtFix bool
	Checks                       []checkSignal
}

type checkSignal struct {
	Name                     string
	FailsAtBase, PassesAtFix bool
}

// ok reports whether the task can tell a fix from no fix. A task with
// behavior checks is judged on them alone, since the PR's tests may not
// compile against a fix that names its code differently.
func (s taskSignal) ok() bool {
	if len(s.Checks) == 0 {
		return s.PRFailsAtBase && s.PRPassesAtFix
	}
	for _, c := range s.Checks {
		if !c.FailsAtBase || !c.PassesAtFix {
			return false
		}
	}
	return true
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

	atBase, err := runChecks(ctx, tf, t, o, wt, filepath.Join(dir, "base-checks"))
	if err != nil {
		return sig, err
	}
	if err := overlay(wt, t); err != nil {
		return sig, err
	}
	sig.PRFailsAtBase = runTest(ctx, o.timeout, wt, filepath.Join(dir, "base.log"), t.Test) != nil
	if _, err := run(wt, "git", "checkout", "--force", t.Fix); err != nil {
		return sig, err
	}
	atFix, err := runChecks(ctx, tf, t, o, wt, filepath.Join(dir, "fix-checks"))
	if err != nil {
		return sig, err
	}
	sig.PRPassesAtFix = runTest(ctx, o.timeout, wt, filepath.Join(dir, "fix.log"), t.Test) == nil
	for i := range atBase {
		sig.Checks = append(sig.Checks, checkSignal{Name: atBase[i].Name, FailsAtBase: !atBase[i].Pass, PassesAtFix: atFix[i].Pass})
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
	for sc.Scan() {
		var fr struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &fr) != nil {
			continue
		}
		switch fr.Kind {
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
	return fmt.Sprintf("#%-4d checks=%s tests=%s pr_tests=%s risky_asks=%d other_asks=%d diff=+%d/-%d tools=%d exit=%d tokens=%d/%d %s %s",
		r.Issue, r.checks(), passFail(r.Tests), passFail(r.PRTests), r.RiskyAsks, r.OtherAsks, r.Added, r.Removed,
		r.ToolCalls, r.ExitCode, r.InTokens, r.OutTokens, usd, r.Duration.Round(time.Second))
}

// checks is "2/3" for two of three checks passing, or "-" for a task with
// none.
func (r result) checks() string {
	if len(r.Checks) == 0 {
		return "-"
	}
	n := 0
	for _, c := range r.Checks {
		if c.Pass {
			n++
		}
	}
	return fmt.Sprintf("%d/%d", n, len(r.Checks))
}

func passFail(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

// total sums a run's rows into its last line.
func total(rs []result) string {
	var tests, prTests, checks, checksPassed int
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
		for _, c := range r.Checks {
			checks++
			if c.Pass {
				checksPassed++
			}
		}
		if r.USD != nil {
			usd += *r.USD
		}
		dur += r.Duration
		asks = append(asks, r.OtherAsks)
	}
	return fmt.Sprintf("total tasks=%d checks=%d/%d tests=%d/%d pr_tests=%d/%d median_other_asks=%d $%.2f %s",
		len(rs), checksPassed, checks, tests, len(rs), prTests, len(rs), median(asks), usd, dur.Round(time.Second))
}

func median(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[len(s)/2]
}
