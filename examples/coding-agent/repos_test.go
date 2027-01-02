package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// taskFile writes a task file with one task for each issue, and loads it.
func taskFile(t *testing.T, name, tasks string) *TaskFile {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(p, []byte(`{"name": "`+name+`", "repo": ".", "tasks": [`+tasks+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tf, err := loadTasks(p)
	if err != nil {
		t.Fatal(err)
	}
	return tf
}

// Two repos can both have an issue 561, and each gets its own spec, folder
// and name in the report.
func TestTasksOfTwoReposDoNotMix(t *testing.T) {
	const task = `{"issue": 561, "base": "a", "fix": "b", "test": ["true"]}`
	for _, tc := range []struct {
		name, id, label string
		spec            *Spec
	}{
		{"", "561", "#561", &spec561},
		{"elsewhere", "elsewhere-561", "elsewhere-561", nil},
	} {
		got := taskFile(t, tc.name, task).Tasks[0]
		if got.spec() != tc.spec {
			t.Errorf("%q: the wrong spec, or none", tc.name)
		}
		if got.id() != tc.id || got.label() != tc.label {
			t.Errorf("%q: id %s and label %s, want %s and %s", tc.name, got.id(), got.label(), tc.id, tc.label)
		}
		if line := (result{Repo: got.repo, Issue: got.Issue}).line(); !strings.HasPrefix(line, tc.label+" ") {
			t.Errorf("%q: report line %q", tc.name, line)
		}
	}
}

// quietAgent runs argv as the agent, and reports nothing.
type quietAgent []string

func (a quietAgent) command(agentRun) (argv, env []string, err error) { return a, nil, nil }
func (quietAgent) read(string, *result) error                         { return nil }

// The setup command runs in every tree before anything reads it: the agent's,
// -check's at both commits, and each tree a spec grades.
func TestSetupRunsInEveryTree(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tf, err := stubTasks(filepath.Join(dir, "stub"), "http://127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "setup.log")
	tf.Setup = []string{"sh", "-c", `echo "$PWD $(ls stats | grep -c '^max.go')" >> "$0"`, log}
	ran := func() []string {
		b, _ := os.ReadFile(log)
		os.Remove(log)
		return strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), dir, "")), "\n")
	}
	o := options{out: filepath.Join(dir, "out"), timeout: time.Minute, agent: quietAgent{"test", "-s", log}}
	task := tf.Tasks[0]

	res, err := runTask(t.Context(), tf, task, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Error("setup had not run when the agent started")
	}
	if got, want := ran(), []string{"/out/1/repo 0"}; !slices.Equal(got, want) {
		t.Errorf("a run set up %q, want %q", got, want)
	}

	if _, err := checkTask(t.Context(), tf, task, o); err != nil {
		t.Fatal(err)
	}
	trees := "/out/check/1/"
	if got, want := ran(), []string{trees + "repo 0", trees + "repo 1", trees + "spec/trees/base 0", trees + "spec/trees/fix 1"}; !slices.Equal(got, want) {
		t.Errorf("-check set up %q, want %q", got, want)
	}

	tf.Setup = []string{"sh", "-c", "echo no lockfile >&2; exit 1"}
	if _, err := runTask(t.Context(), tf, task, o); err == nil || !strings.Contains(err.Error(), "no lockfile") {
		t.Errorf("a setup that fails: %v", err)
	}
}

// Without the repo on this machine, the error gives the command that gets it.
func TestMissingCheckoutSaysHowToGetIt(t *testing.T) {
	tf, err := stubTasks(filepath.Join(t.TempDir(), "stub"), "http://127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	if err := tf.checkRepo(tf.Tasks); err != nil {
		t.Errorf("a checkout with both commits: %v", err)
	}
	tf.Clone = "https://example.com/elsewhere"
	gone := *tf
	gone.Repo = filepath.Join(t.TempDir(), "elsewhere")
	if err := gone.checkRepo(gone.Tasks); err == nil || !strings.Contains(err.Error(), "git clone https://example.com/elsewhere "+gone.Repo) {
		t.Errorf("no checkout: %v", err)
	}
	old := slices.Clone(tf.Tasks)
	old[0].Fix = strings.Repeat("1", 40)
	if err := tf.checkRepo(old); err == nil || !strings.Contains(err.Error(), "git -C "+tf.Repo+" fetch") {
		t.Errorf("a checkout without the fix: %v", err)
	}
}

// -pick finds the PRs that changed a test file by the task file's pattern, and
// gives two tests in one folder one argument.
func TestPickMatchesTheReposTestFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gh is a shell script here")
	}
	tf, err := stubTasks(filepath.Join(t.TempDir(), "stub"), "http://127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	gh := `#!/bin/sh
case "$1" in
issue) echo '{"title": "T", "body": "B"}' ;;
pr) echo '[
 {"number": 8, "closingIssuesReferences": [{"number": 7}], "mergeCommit": {"oid": "FIX"}, "files": [{"path": "src/a.ts"}, {"path": "src/tests/a.spec.ts"}, {"path": "src/tests/b.spec.ts"}]},
 {"number": 9, "closingIssuesReferences": [{"number": 6}], "mergeCommit": {"oid": "FIX"}, "files": [{"path": "x/a_test.go"}]}]' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(strings.ReplaceAll(gh, "FIX", tf.Tasks[0].Fix)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tc := range []struct {
		match string
		issue int
		test  []string
	}{
		{"", 6, []string{"run", "./x"}},
		{`\.spec\.ts$`, 7, []string{"run", "./src/tests"}},
	} {
		tf.TestMatch, tf.TestPrefix = tc.match, []string{"run"}
		var out bytes.Buffer
		if err := pick(&out, tf, 10); err != nil {
			t.Fatal(err)
		}
		var got []Task
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Issue != tc.issue || !slices.Equal(got[0].Test, tc.test) {
			t.Errorf("testMatch %q picked %+v, want issue %d tested by %q", tc.match, got, tc.issue, tc.test)
		}
	}
}

// -mutants changes Go code, so it says so when the fix has none.
func TestMutantsNeedAGoChange(t *testing.T) {
	tf, err := stubTasks(filepath.Join(t.TempDir(), "stub"), "http://127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	task := tf.Tasks[0]
	task.Base = task.Fix
	if _, err := runMutants(t.Context(), tf, task, task.spec(), 5, t.TempDir()); err == nil || !strings.Contains(err.Error(), "no Go line") {
		t.Errorf("err = %v", err)
	}
}

// Every task from another repo has a spec. Its PR's own tests may not compile
// against an agent's fix, so they can't be the grade.
func TestOtherReposTasksHaveSpecs(t *testing.T) {
	for repo := range specs {
		if repo == "" {
			continue
		}
		tf, err := loadTasks("tasks/" + repo + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if tf.Clone == "" {
			t.Errorf("%s has no clone address", repo)
		}
		for _, task := range tf.Tasks {
			if task.spec() == nil {
				t.Errorf("%s has no spec", task.id())
			}
		}
	}
}

// config.json is dogfood's config for a repo that isn't chakra. Only the
// instructions and the readable folders differ, so scores from two repos
// compare the same agent.
func TestConfigMatchesDogfoods(t *testing.T) {
	var ours, dogfood map[string]any
	if err := readJSON("config.json", &ours); err != nil {
		t.Fatal(err)
	}
	if err := readJSON("../dogfood/config.json", &dogfood); err != nil {
		t.Fatal(err)
	}
	if s, _ := ours["instructions"].(string); strings.Contains(s, "chakra") {
		t.Errorf("the instructions are about chakra: %s", s)
	}
	for _, c := range []map[string]any{ours, dogfood} {
		delete(c, "instructions")
		delete(c["approval"].(map[string]any), "readable")
	}
	if !reflect.DeepEqual(ours, dogfood) {
		t.Errorf("config.json = %v\nwant dogfood's %v", ours, dogfood)
	}
}
