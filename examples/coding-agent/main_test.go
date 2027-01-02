package main

import (
	"bytes"
	"context"
	"encoding/json"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStubRun runs the whole exercise on the scripted model, as `make
// coding-agent-exercise` does with no LIVE.
func TestStubRun(t *testing.T) {
	var out bytes.Buffer
	if err := mainErr([]string{"-out", t.TempDir()}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"#1    spec=3/3 tests=PASS pr_tests=PASS risky_asks=1 other_asks=0 diff=+15/-0 tools=4 steps=5 first_edit=2 rereads=0 compactions=0 lost_rereads=0 exit=0 tokens=5000/500", "edit_call=2 outside=0", "#3    spec=1/1 tests=PASS", "edits=1/1", "hand_edit=kept", "total tasks=2 spec=4/4 tests=2/2 pr_tests=2/2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestOutWithACommaIsRefused(t *testing.T) {
	err := mainErr([]string{"-out", filepath.Join(t.TempDir(), "506,531")}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "comma") {
		t.Errorf("err = %v, want one about the comma", err)
	}
}

// TestStubRunWithoutTheFixFails shows the grade comes from the PR's tests:
// an agent that only reads and runs the tests passes the existing tests,
// fails the overlaid ones, and passes only the spec's guard.
func TestStubRunWithoutTheFixFails(t *testing.T) {
	saved := stubScript
	t.Cleanup(func() { stubScript = saved })
	stubScript = []stubReply{saved[0], saved[2], {text: "Nothing to change."}}

	var out bytes.Buffer
	err := mainErr([]string{"-out", t.TempDir()}, &out)
	if err == nil || !strings.Contains(err.Error(), "tests should pass") || !strings.Contains(err.Error(), "the diff is empty") {
		t.Fatalf("err = %v, want checkStub to fail on tests and diff\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "spec=1/3 tests=PASS pr_tests=FAIL") {
		t.Errorf("want spec=1/3 tests=PASS pr_tests=FAIL:\n%s", out.String())
	}
}

// checkStubTask runs -check's work on the stub task, after edit changes it.
func checkStubTask(t *testing.T, edit func(*Task)) taskSignal {
	t.Helper()
	tf, err := stubTasks(t.TempDir(), "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	edit(&tf.Tasks[0])
	sig, err := checkTask(context.Background(), tf, tf.Tasks[0], options{out: t.TempDir(), timeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// The stub task's PR tests and spec cases fail at base and pass at fix, and
// its guard passes at both.
func TestCheckTellsFixFromNoFix(t *testing.T) {
	sig := checkStubTask(t, func(*Task) {})
	if !sig.PRFailsAtBase || !sig.PRPassesAtFix || !sig.HasSpec || len(sig.Spec) > 0 || !sig.ok() {
		t.Errorf("got %+v, want a task that is ok", sig)
	}
}

// -check on a task file prints a line per task. The file can't hold the stub
// task's spec, so this one is judged on its PR tests.
func TestCheckReadsATaskFile(t *testing.T) {
	dir := t.TempDir()
	tf, err := stubTasks(dir, "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tf)
	path := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := mainErr([]string{"-check", "-tasks", path, "-out", t.TempDir()}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := "#1    base+pr_tests=FAIL fix=PASS ok"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

// TestCheckFlagsATaskWithNoSignal fails -check when a task has no spec and
// the PR's tests already pass at base, so it can't tell a fix from no fix.
func TestCheckFlagsATaskWithNoSignal(t *testing.T) {
	sig := checkStubTask(t, func(task *Task) {
		task.TestFiles = []string{"stats/stats_test.go"}
		task.ownSpec = nil
	})
	if sig.PRFailsAtBase || !sig.PRPassesAtFix || sig.ok() {
		t.Errorf("got %+v, want the PR tests to pass at base and fix, and the task not ok", sig)
	}
}

func TestReadCountsRereadsAfterACompaction(t *testing.T) {
	read := `{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":1,"toolCall":{"name":"read_file","args":{"path":"a.go"}}}}}` + "\n"
	compaction := `{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"compaction","step":2,"compaction":{"before":109,"after":9}}}}` + "\n"
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(read+read+compaction+read+compaction+read+`{"kind":"summary","payload":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var r result
	if err := (agentchat{}).read(path, &r); err != nil {
		t.Fatal(err)
	}
	if r.Compactions != 2 || r.Rereads != 3 || r.LostRereads != 2 {
		t.Errorf("compactions=%d rereads=%d lost_rereads=%d, want 2, 3 and 2", r.Compactions, r.Rereads, r.LostRereads)
	}
}

func TestReadTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := `{"kind":"run-start","payload":{}}
{"kind":"ask-denied","payload":{"message":"Run in the seatbelt sandbox:\n  git push\nin /w"}}
not json
{"kind":"ask-denied","payload":{"message":"Delete x?"}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":1,"toolCall":{"name":"read_file","args":{"path":"a.go"}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-end","step":1,"toolCall":{"name":"read_file","args":{"path":"a.go"}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":2,"toolCall":{"name":"read_file","args":{"path":"b.go","start_line":1,"end_line":50}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":2,"toolCall":{"name":"read_file","args":{"path":"b.go","start_line":51,"end_line":90}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":3,"toolCall":{"name":"read_file","args":{"path":"a.go"}}}}}
{"kind":"sub-agent-event","payload":{"SubAgent":{"Event":{"kind":"tool-begin","step":1,"toolCall":{"name":"write_file","args":{"path":"x"}}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":4,"toolCall":{"name":"edit_file","args":{"path":"a.go"}}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-end","step":4,"toolCall":{"name":"edit_file","args":{"path":"a.go","expect_hash":"0123456789ab","edits":[{"old":"two","new":"three"},{"old":"x","new":""}]}},"toolResult":{"isError":true}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-end","step":4,"toolCall":{"name":"apply_patch","args":{"input":"*** Begin"}},"toolResult":{}}}}
{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-begin","step":5,"toolCall":{"name":"write_file","args":{"path":"c.go"}}}}}
{"kind":"summary","payload":{"toolCalls":7,"steps":0,"usd":0.25,"exitCode":2,"usage":{"inputTokens":900,"outputTokens":40}}}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	var r result
	if err := (agentchat{}).read(path, &r); err != nil {
		t.Fatal(err)
	}
	if r.RiskyAsks != 1 || r.OtherAsks != 1 || len(r.AskMessages) != 2 || r.ToolCalls != 7 || r.InTokens != 900 || r.OutTokens != 40 || r.ExitCode != 2 || r.USD == nil || *r.USD != 0.25 {
		t.Errorf("got %+v", r)
	}
	// The run hit the step limit, so the summary says 0 steps, and the
	// events say 5.
	if r.Steps != 5 || r.FirstEdit != 4 || r.Rereads != 1 {
		t.Errorf("steps=%d first_edit=%d rereads=%d, want 5, 4 and 1", r.Steps, r.FirstEdit, r.Rereads)
	}
	if r.EditCall != 5 {
		t.Errorf("edit_call=%d, want 5", r.EditCall)
	}
	if r.Edits != 2 || r.FailedEdits != 1 || r.EditChars != 18 {
		t.Errorf("edits=%d failed=%d chars=%d, want 2, 1 and 18", r.Edits, r.FailedEdits, r.EditChars)
	}

	if err := os.WriteFile(path, []byte(`{"kind":"run-start","payload":{}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (agentchat{}).read(path, &r); err == nil || !strings.Contains(err.Error(), "no summary frame") {
		t.Errorf("err = %v, want no summary frame", err)
	}
}

func TestParseShortstat(t *testing.T) {
	for in, want := range map[string][2]int{
		" 3 files changed, 84 insertions(+), 12 deletions(-)\n": {84, 12},
		" 1 file changed, 1 insertion(+)\n":                     {1, 0},
		" 1 file changed, 2 deletions(-)\n":                     {0, 2},
		"":                                                      {0, 0},
	} {
		a, r := parseShortstat(in)
		if a != want[0] || r != want[1] {
			t.Errorf("parseShortstat(%q) = %d, %d, want %v", in, a, r, want)
		}
	}
}

func TestSelectTasks(t *testing.T) {
	all := []Task{{Issue: 5}, {Issue: 7}, {Issue: 9}}
	got, err := selectTasks(all, "#9, 5")
	if err != nil || len(got) != 2 || got[0].Issue != 9 || got[1].Issue != 5 {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := selectTasks(all, "6"); err == nil {
		t.Error("want an error for an issue with no task")
	}
}

// TestCheckFlagsACaseWithNoSignal fails a task whose issue case already
// passes at base, even though its PR tests have signal.
func TestCheckFlagsACaseWithNoSignal(t *testing.T) {
	sig := checkStubTask(t, func(task *Task) {
		sum := stubSpec.Cases[2]
		sum.Source = Issue("stats has Sum")
		task.ownSpec = &Spec{Cases: []Case{sum}}
	})
	if !sig.PRFailsAtBase || !sig.PRPassesAtFix || sig.ok() {
		t.Errorf("got %+v, want PR tests with signal and the task not ok", sig)
	}
}

// TestCheckoutHidesTheFix shows a task's repo can't reach the fix commit
// through its history, while the driver can still read the fix by hash.
func TestCheckoutHidesTheFix(t *testing.T) {
	dir := t.TempDir()
	tf, err := stubTasks(dir, "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	task := tf.Tasks[0]
	wt, err := checkout(tf.Repo, filepath.Join(dir, "task"), task.Base)
	if err != nil {
		t.Fatal(err)
	}
	all, err := run(wt, "git", "log", "--all", "--format=%H")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, task.Fix) || !strings.Contains(all, task.Base) {
		t.Errorf("git log --all in the task repo:\n%s\nwant base %s and not fix %s", all, task.Base, task.Fix)
	}
	if _, err := run(wt, "git", "cat-file", "-e", task.Fix); err != nil {
		t.Errorf("the driver can't read the fix by hash: %v", err)
	}
}

// TestProbesAreGofmtClean holds the probes to gofmt. Go's build
// skips testdata, so nothing else in this module reads them, but the
// repo's make check-fmt does.
func TestProbesAreGofmtClean(t *testing.T) {
	n := 0
	err := filepath.WalkDir(filepath.Join("tasks", "testdata"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		n++
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, err := format.Source(src)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if !bytes.Equal(src, out) {
			t.Errorf("%s is not gofmt-clean; run gofmt -w on it", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("found no probe under tasks/testdata")
	}
}

func TestRiskyAsk(t *testing.T) {
	for msg, want := range map[string]bool{
		"Run in the sandbox-exec sandbox:\n  git push\nin /w":                true,
		"Run OUTSIDE the sandbox, with full access to this machine:\n  make": true,
		`Allow tool call "shell" with {"command": "[\"git\", \"push\"]"}?`:   true,
		`Allow tool call "write_file" with {"path": "a.go"}?`:                false,
		"Delete stats/old.go?": false,
	} {
		if got := riskyAsk(msg); got != want {
			t.Errorf("riskyAsk(%q) = %v, want %v", msg, got, want)
		}
	}
}

// Reading the next range of a file is paging, not a re-read (#686).
func TestLineSetCountsOnlyCoveredReads(t *testing.T) {
	var l lineSet
	steps := []struct {
		start, end int
		covered    bool
	}{
		{1, 50, false},
		{51, 100, false},
		{20, 80, true},
		{90, 120, false},
		{1, 120, true},
		{0, 0, false},
		{500, 600, true},
	}
	for _, s := range steps {
		if got := l.add(s.start, s.end); got != s.covered {
			t.Errorf("add(%d, %d) = %v, want %v", s.start, s.end, got, s.covered)
		}
	}
}

// With -spec-given the agent reads each assumed name once, and its score has
// a name of its own.
func TestSpecGiven(t *testing.T) {
	task := Task{Issue: 661, Title: "T", Body: "B"}
	given := task.spec().assumptions()
	if len(given) != 3 {
		t.Fatalf("#661 assumes %q, want 3 texts", given)
	}
	p := prompt(task, given)
	for _, g := range given {
		if strings.Count(p, g) != 1 {
			t.Errorf("the prompt has %q %d times", g, strings.Count(p, g))
		}
	}
	if p := prompt(task, nil); strings.Contains(p, "leaves some names open") {
		t.Errorf("a prompt with nothing given: %s", p)
	}
	r := result{Issue: 661, Spec: &specScore{9, 10, 2}, SpecGiven: true}
	for _, got := range []string{r.line(), total([]result{r})} {
		if !strings.Contains(got, " spec_given=9/10 (2 assumed) ") || strings.Contains(got, " spec=") {
			t.Errorf("report: %s", got)
		}
	}
}

// An assumption's text goes to the agent, so it can't mention how the PR or
// another run did it.
func TestAssumptionsGiveAwayNoRun(t *testing.T) {
	for issue, spec := range specs[""] {
		for _, a := range spec.assumptions() {
			if low := strings.ToLower(a); strings.Contains(low, "pr #") || strings.Contains(low, "agent run") || strings.Contains(low, "the issue") {
				t.Errorf("#%d: %q", issue, a)
			}
		}
	}
}
