// Command coding-agent is mission #604's exercise. It replays closed issues
// headless: for each task it checks out the PR's parent commit, gives the
// agent the issue, and grades the change against a spec written from the issue.
// The agent is chakra's, through `agentchat exec`, or with -agent it is Codex or
// Claude Code. With neither -live nor -agent it runs one task on a scripted model.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func main() {
	if err := mainErr(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "coding-agent:", err)
		os.Exit(1)
	}
}

func mainErr(argv []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("coding-agent", flag.ContinueOnError)
	tasksPath := fs.String("tasks", "tasks/chakra.json", "the task file")
	live := fs.String("live", "", "the connection in the task file's config to run on; empty runs the stub task on a scripted model")
	agentName := fs.String("agent", "agentchat", "who works on the tasks: agentchat, codex (bills OPENAI_API_KEY) or claude (uses your Claude Code login)")
	model := fs.String("model", "", "the model for -agent codex or claude (default: gpt-5.5 for codex, Claude Code's own for claude)")
	only := fs.String("only", "", "comma-separated issue numbers to run, instead of every task")
	out := fs.String("out", "", "where transcripts, diffs and test logs go (default: a new temp directory)")
	binary := fs.String("agentchat", "", "the agentchat binary (default: build surfaces/chat)")
	timeout := fs.Duration("timeout", 30*time.Minute, "the limit on one agent run, and on each test run")
	keep := fs.Bool("keep", false, "keep each task's worktree")
	editToolsFlag := fs.String("edit-tools", "", "comma-separated edit tools to offer, such as edit_ranges, set as the connection's editTools in a copy of the config")
	compactAt := fs.Int("compact-at", 0, "how many tokens the conversation may reach before older messages are summarized, set in a copy of the config (default: the config's)")
	promptAdd := fs.String("prompt-add", "", "text to add to the end of the config's instructions, in a copy of the config")
	promptFile := fs.String("prompt-file", "", "a text file to use in place of the preset's prompt, to compare two prompts")
	preset := fs.String("preset", "coding", "agentchat's --preset: a name, a combination such as coding,reviewer, or the full path of a preset's folder")
	habitRuns := fs.Int("habits", 0, "run the habit cases this many times each, instead of the tasks (-only takes case names). With no -live, a scripted model answers each one without doing anything")
	jobs := fs.Int("jobs", 4, "with -habits, how many runs go at once")
	practicesFile := fs.String("practices", "", "a JSON file of workspace fields, such as practices.json, added to a copy of the workspace file, so practices check each answer")
	checksFile := fs.String("checks", "", "a JSON file of exec fields, such as checks.json, added to a copy of the workspace file, so checks and formatters run after each edit")
	commit := fs.String("commit", "", "the chakra commit the agent is built from, kept in run.json")
	record := fs.String("record", "", "the directory run.json goes to (default: -out), so a run can be kept without its much larger logs")
	saveRequests := fs.Bool("save-requests", false, "keep each model call's exact request under <out>/<issue>/requests, for benchmarks/replay")
	check := fs.Bool("check", false, "run no agent; show that each task's PR tests and spec cases fail at base and pass at fix")
	spec := fs.Bool("spec", false, "run no agent; grade base, fix and each -diffs tree against each task's spec")
	given := fs.Bool("spec-given", false, "add the names each spec assumes to its prompt, and print the score as spec_given")
	seeds := fs.Int("seeds", 30, "with -spec, how many seeds each fuzzer runs on each tree")
	mutants := fs.Int("mutants", 0, "with -spec, also try this many small changes to the fix, and count how many each spec catches; -1 tries every one")
	diffs := fs.String("diffs", "", "with -spec, comma-separated label=dir pairs: an exercise output dir whose <issue>/agent.diff is graded too")
	pickN := fs.Int("pick", 0, "list candidate tasks from the last N merged PRs of the task file's repo, and exit")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	ctx := context.Background()

	if *out == "" {
		d, err := os.MkdirTemp("", "coding-agent-")
		if err != nil {
			return err
		}
		*out = d
	}
	// agentchat's --workspace and go tool covdata's -i split on commas, so
	// every case under such a directory fails.
	if strings.Contains(*out, ",") {
		return fmt.Errorf("-out %q has a comma, which splits a path in two", *out)
	}
	ag, err := newAgent(*agentName, *model)
	if err != nil {
		return err
	}
	if *agentName != "agentchat" && *live != "" {
		return fmt.Errorf("-live picks agentchat's connection, so it doesn't go with -agent %s", *agentName)
	}
	if *agentName != "agentchat" && *editToolsFlag != "" {
		return fmt.Errorf("-edit-tools sets agentchat's edit tools, so it doesn't go with -agent %s", *agentName)
	}
	if *agentName != "agentchat" && (*compactAt != 0 || *promptAdd != "" || *promptFile != "" || *habitRuns > 0 || *preset != "coding") {
		return fmt.Errorf("-compact-at, -prompt-add, -prompt-file, -preset and -habits change or read agentchat's config, so they don't go with -agent %s", *agentName)
	}
	if *habitRuns < 0 || *jobs < 1 {
		return fmt.Errorf("-habits %d -jobs %d: want 0 or more runs, and at least one job", *habitRuns, *jobs)
	}
	if *compactAt < 0 {
		return fmt.Errorf("-compact-at %d: want a number of tokens", *compactAt)
	}
	if *agentName != "agentchat" && *practicesFile != "" {
		return fmt.Errorf("-practices sets what agentchat checks, so it doesn't go with -agent %s", *agentName)
	}
	if *agentName != "agentchat" && *checksFile != "" {
		return fmt.Errorf("-checks sets what agentchat runs after an edit, so it doesn't go with -agent %s", *agentName)
	}
	if *agentName != "agentchat" && *saveRequests {
		return fmt.Errorf("-save-requests keeps agentchat's model calls, so it doesn't go with -agent %s", *agentName)
	}
	buildCache, modCache, err := goCaches(*out)
	if err != nil {
		return err
	}
	o := options{agent: ag, buildCache: buildCache, modCache: modCache, agentchat: *binary, preset: *preset, active: *live, out: *out, timeout: *timeout, keep: *keep, specGiven: *given, saveRequests: *saveRequests}

	var tf *TaskFile
	stub := *agentName == "agentchat" && *live == "" && !*check && !*spec && *pickN == 0 && *habitRuns == 0
	if stub {
		srv := stubModel(*out)
		defer srv.Close()
		var err error
		if tf, err = stubTasks(filepath.Join(*out, "stub"), srv.URL); err != nil {
			return err
		}
		tf.Tasks = append(tf.Tasks, stubHandTask(tf.Tasks[0]))
	} else {
		var err error
		if tf, err = loadTasks(*tasksPath); err != nil {
			return err
		}
	}
	if *pickN > 0 {
		return pick(stdout, tf, *pickN)
	}
	var tasks []Task
	var cases []habit
	if *habitRuns > 0 {
		cases, err = pickHabits(*only)
	} else {
		tasks, err = selectTasks(tf.Tasks, *only)
	}
	if err != nil {
		return err
	}
	if err := tf.checkRepo(tasks); err != nil {
		return err
	}

	if *spec {
		return specTasks(ctx, tf, tasks, *diffs, specOptions{seeds: *seeds, mutants: *mutants}, *out, stdout)
	}

	if *check {
		bad := 0
		for _, t := range tasks {
			sig, err := checkTask(ctx, tf, t, o)
			if err != nil {
				return fmt.Errorf("%s: %w", t.label(), err)
			}
			verdict := "ok"
			if !sig.ok() {
				verdict = "BAD"
				bad++
			}
			fmt.Fprintf(stdout, "%-5s base+pr_tests=%s fix=%s %s\n", t.label(), passFail(!sig.PRFailsAtBase), passFail(sig.PRPassesAtFix), verdict)
			for _, p := range sig.Spec {
				fmt.Fprintf(stdout, "      spec %s\n", p)
			}
		}
		if bad > 0 {
			return fmt.Errorf("%d task(s) can't tell a fix from no fix; logs in %s", bad, filepath.Join(*out, "check"))
		}
		return nil
	}

	if *agentName == "agentchat" && o.agentchat == "" {
		if o.agentchat, err = buildAgentchat(*out); err != nil {
			return err
		}
	}
	scripted := *habitRuns > 0 && *live == ""
	if scripted {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		srv := idleModel()
		defer srv.Close()
		tf.Config = filepath.Join(*out, "scripted.json")
		if err := os.WriteFile(tf.Config, []byte(stubConfig(srv.URL)), 0o644); err != nil {
			return err
		}
	}
	if *habitRuns == 0 {
		fmt.Fprintf(stdout, "coding-agent: %d task(s) for %s, output in %s\n", len(tasks), *agentName, *out)
	}
	changes := configChanges{connection: *live, compactAt: *compactAt, promptAdd: *promptAdd}
	if *promptFile != "" {
		if changes.prompt, err = readPrompt(*promptFile); err != nil {
			return err
		}
		o.preset += ",-prompt"
	}
	if *editToolsFlag != "" {
		changes.editTools = strings.Split(*editToolsFlag, ",")
	}
	if changes.any() {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		if tf.Config, err = changes.write(tf.path(tf.Config), *out); err != nil {
			return err
		}
	}
	if *practicesFile != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		if tf.Workspace, err = withPractices(tf.path(tf.Workspace), *practicesFile, *out); err != nil {
			return err
		}
	}
	if *checksFile != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		if tf.Workspace, err = withChecks(tf.path(tf.Workspace), *checksFile, *out); err != nil {
			return err
		}
	}
	if *habitRuns > 0 {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		if scripted {
			// The task file's workspace needs gopls and a sandbox, and a CI
			// runner has neither.
			tf.Workspace = filepath.Join(*out, "stub-workspace.json")
			if err := os.WriteFile(tf.Workspace, []byte(stubWorkspace), 0o644); err != nil {
				return err
			}
		}
		if tf.Workspace, err = habitWorkspace(tf.path(tf.Workspace), *out); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "coding-agent: %d habit(s), %d time(s) each, output in %s\n", len(cases), *habitRuns, *out)
		rows, err := runHabits(ctx, tf, cases, *habitRuns, *jobs, o, stdout)
		if err == nil && scripted {
			err = checkIdle(rows)
		}
		return err
	}
	// run.json is for the coding page, which compares chakra's tools by model.
	recorded := *agentName == "agentchat" && !stub
	arm := ""
	if recorded {
		if arm, err = armOf(tf.path(tf.Config), tf.path(tf.Workspace), *live, *given); err != nil {
			return err
		}
		arm += changes.armSuffix()
		if *preset != "coding" {
			arm += "+preset-" + filepath.Base(*preset)
		}
		if slices.ContainsFunc(tasks, func(t Task) bool { return t.HandEdit != nil }) {
			arm += "+hand-edit"
		}
	}
	if *record == "" {
		*record = *out
	}
	started := time.Now()
	var results []result
	for _, t := range tasks {
		r, err := runTask(ctx, tf, t, o)
		if err != nil {
			return fmt.Errorf("%s: %w", t.label(), err)
		}
		fmt.Fprintln(stdout, r.line())
		results = append(results, r)
		if recorded {
			if err := writeRun(*record, *live, arm, *commit, started, results); err != nil {
				return err
			}
		}
	}
	fmt.Fprintln(stdout, total(results))
	if stub {
		if err := checkStub(results[0]); err != nil {
			return err
		}
		return checkHandEditStub(results[1])
	}
	return nil
}

// checkStub fails the stub run when the scripted agent's task didn't come
// out as its script makes it: its spec and both test runs pass, its push is
// the one ask, it adds one file, and every call has a price.
func checkStub(r result) error {
	var why []string
	if !r.Tests || !r.PRTests {
		why = append(why, "tests should pass before and after the overlay")
	}
	if got := r.Spec.String(); got != "3/3" {
		why = append(why, fmt.Sprintf("spec=%s, want 3/3", got))
	}
	if r.RiskyAsks != 1 || r.OtherAsks != 0 {
		why = append(why, fmt.Sprintf("risky_asks=%d other_asks=%d, want 1 and 0", r.RiskyAsks, r.OtherAsks))
	}
	if r.Added == 0 {
		why = append(why, "the diff is empty")
	}
	if r.ExitCode != 0 {
		why = append(why, fmt.Sprintf("exec exited %d", r.ExitCode))
	}
	if r.USD == nil {
		why = append(why, "no cost was recorded")
	}
	if len(why) > 0 {
		return fmt.Errorf("stub run: %s", strings.Join(why, "; "))
	}
	return nil
}

// checkHandEditStub fails the stub run when the agent's edit and the one made by
// hand aren't both in the file, or the agent needed a second read to get there.
func checkHandEditStub(r result) error {
	if r.HandEdit != "kept" || r.Spec.String() != "1/1" || !r.Tests || r.FailedEdits != 0 || r.Rereads != 0 || r.ExitCode != 0 {
		return fmt.Errorf("stub run with an edit by hand: want hand_edit=kept, spec=1/1, passing tests, no failed edit, no re-read and exit 0, got\n%s", r.line())
	}
	return nil
}

func selectTasks(all []Task, only string) ([]Task, error) {
	if only == "" {
		return all, nil
	}
	var picked []Task
	for _, s := range strings.Split(only, ",") {
		n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(s), "#"))
		if err != nil {
			return nil, fmt.Errorf("-only: %q is not an issue number", s)
		}
		i := slices.IndexFunc(all, func(t Task) bool { return t.Issue == n })
		if i < 0 {
			return nil, fmt.Errorf("-only: no task for issue #%d", n)
		}
		picked = append(picked, all[i])
	}
	return picked, nil
}

// buildAgentchat builds surfaces/chat into dir. The exercise runs from
// examples/coding-agent, two levels below the repo root.
func buildAgentchat(dir string) (string, error) {
	bin, err := filepath.Abs(filepath.Join(dir, "agentchat"))
	if err != nil {
		return "", err
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join("..", "..", "surfaces", "chat")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("building agentchat: %w", err)
	}
	return bin, nil
}

// specTasks grades every selected task that has a spec.
func specTasks(ctx context.Context, tf *TaskFile, tasks []Task, diffs string, o specOptions, out string, w io.Writer) error {
	var dirs []candidate
	for _, pair := range strings.Split(diffs, ",") {
		if pair == "" {
			continue
		}
		label, dir, ok := strings.Cut(pair, "=")
		if !ok {
			return fmt.Errorf("-diffs %q: want label=dir", pair)
		}
		dirs = append(dirs, candidate{Label: label, Diff: dir})
	}
	ran := 0
	for _, t := range tasks {
		spec := t.spec()
		if spec == nil {
			continue
		}
		var cands []candidate
		for _, d := range dirs {
			p := filepath.Join(d.Diff, t.id(), "agent.diff")
			if st, err := os.Stat(p); err == nil && st.Size() > 0 {
				cands = append(cands, candidate{Label: d.Label, Diff: p})
			}
		}
		if err := runSpec(ctx, tf, t, spec, cands, o, out, w); err != nil {
			return fmt.Errorf("%s: %w", t.label(), err)
		}
		ran++
	}
	if ran == 0 {
		return fmt.Errorf("no selected task has a spec")
	}
	return nil
}
