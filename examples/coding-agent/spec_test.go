package main

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDecodeRun(t *testing.T) {
	r := decodeRun([]byte(strings.Join([]string{
		`{"kind":"run-start","payload":{}}`,
		`{"kind":"runner-event","payload":{"ToolSource":"subagent:helper","RunnerEvent":{"kind":"tool-begin","step":1,"toolCall":{"id":"c1","name":"helper"}}}}`,
		`{"kind":"sub-agent-event","payload":{"ToolSource":"test","SubAgent":{"Scope":"helper","Event":{"kind":"tool-end","toolCall":{"id":"c1","name":"echo"}}}}}`,
		`{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"stuck","step":4,"stuck":{"pattern":"repeat","count":3,"steps":[1,2,3]}}}}`,
		`not json`,
		`{"kind":"summary","payload":{"exitCode":2}}`,
	}, "\n")))
	if r.Exit != 2 {
		t.Errorf("Exit = %d, want 2", r.Exit)
	}
	want := []RunEvent{
		{Agent: "main", Kind: "tool-begin", Step: 1, Tool: "helper", CallID: "c1", Source: "subagent:helper"},
		{Agent: "helper", Kind: "tool-end", Tool: "echo", CallID: "c1", Source: "test"},
	}
	if got := r.ToolEvents(); !slices.Equal(got, want) {
		t.Errorf("ToolEvents = %+v\nwant %+v", got, want)
	}
	if got := stuckEnds(r); !slices.Equal(got, []int{3}) {
		t.Errorf("stuckEnds = %v, want [3]", got)
	}
}

func TestWantSource(t *testing.T) {
	cfg := `{"subAgents": [{"name": "helper"}], "fanOut": [{"name": "ask_all"}]}`
	cases := []struct {
		agent, tool, want string
		ok                bool
	}{
		{"main", "echo", "test", true},
		{"helper", "echo", "test", true},
		{"main", "helper", "subagent:helper", true},
		{"main", "ask_all", "fanout:ask_all", true},
		{"triage", "transfer_to_specialist", "", false},
		{"main", "made_up", "", false},
		{"helper", "helper", "", false},
	}
	for _, c := range cases {
		if got, ok := wantSource(cfg, c.agent, c.tool); got != c.want || ok != c.ok {
			t.Errorf("wantSource(%s, %s) = %q, %v; want %q, %v", c.agent, c.tool, got, ok, c.want, c.ok)
		}
	}
}

func TestWantStuckEnds(t *testing.T) {
	cases := []struct {
		steps   string
		repeats int
		want    []int
	}{
		{"aaaaa", 3, []int{3, 4, 5}},
		{"aabbb", 2, []int{2, 4, 5}},
		{"ababab", 2, nil},
		{"aa", 3, nil},
		{"abbba", 3, []int{4}},
	}
	for _, c := range cases {
		got := wantStuckEnds(strings.Split(c.steps, ""), c.repeats)
		if !slices.Equal(got, c.want) {
			t.Errorf("wantStuckEnds(%s, %d) = %v, want %v", c.steps, c.repeats, got, c.want)
		}
	}
}

func TestSourcesMatch(t *testing.T) {
	script := []SpecReply{CallID("c1", "helper", `{}`), CallID("c1", "echo", echoHi), Text("child done"), Text("done")}
	good := Run{Events: []RunEvent{
		{Agent: "main", Kind: "tool-begin", Tool: "helper", Source: "subagent:helper"},
		{Agent: "helper", Kind: "tool-begin", Tool: "echo", Source: "test"},
		{Agent: "helper", Kind: "tool-end", Tool: "echo", Source: "test"},
		{Agent: "main", Kind: "tool-end", Tool: "helper", Source: "subagent:helper"},
	}}
	if err := sourcesMatch(helperConfig, script, good); err != nil {
		t.Errorf("a run that meets the model: %v", err)
	}
	bad := Run{Events: slices.Clone(good.Events)}
	bad.Events[3].Source = ""
	if err := sourcesMatch(helperConfig, script, bad); err == nil || !strings.Contains(err.Error(), `main tool-end helper: ToolSource "", want "subagent:helper"`) {
		t.Errorf("a lost main source: err = %v", err)
	}
	short := Run{Events: good.Events[:1]}
	if err := sourcesMatch(helperConfig, script, short); err == nil || !strings.Contains(err.Error(), "1 tool-begin events for 2 scripted calls") {
		t.Errorf("a missing call: err = %v", err)
	}
}

// A seed gives the same input every time, and the tool-source fuzzer
// soon makes a child reuse its parent's call id.
func TestFuzzersAreSeeded(t *testing.T) {
	for issue, spec := range specs[""] {
		for _, f := range spec.Fuzz {
			if f.Do != nil {
				continue
			}
			gen := func(seed uint64) string {
				in := f.Gen(rand.New(rand.NewPCG(seed, 0)))
				return fmt.Sprint(in.describe(), in.Tools)
			}
			if gen(7) != gen(7) {
				t.Errorf("#%d %s: seed 7 gives two inputs", issue, f.ID)
			}
			if gen(7) == gen(8) && gen(8) == gen(9) {
				t.Errorf("#%d %s: seeds 7 to 9 give one input", issue, f.ID)
			}
		}
	}
	collide := false
	for seed := range 30 {
		s := spec661.Fuzz[0].Gen(rand.New(rand.NewPCG(uint64(seed), 0))).Script
		for i := 0; i+1 < len(s); i++ {
			a, b := s[i], s[i+1]
			if len(a.Calls) > 0 && len(b.Calls) > 0 && a.Calls[0].Tool != "echo" && b.Calls[0].ID == a.Calls[0].ID {
				collide = true
			}
		}
	}
	if !collide {
		t.Error("in 30 seeds no child reuses its parent's call id")
	}
}

// Every issue case quotes its issue word for word, so a case can't claim a
// sentence the issue doesn't have.
func TestSpecQuotesTheIssue(t *testing.T) {
	for repo := range specs {
		t.Run(cmp.Or(repo, "chakra"), func(t *testing.T) { specQuotesTheIssue(t, repo) })
	}
}

func specQuotesTheIssue(t *testing.T, repo string) {
	tf, err := loadTasks("tasks/" + cmp.Or(repo, "chakra") + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if tf.Name != repo {
		t.Errorf("the task file is called %q, and its specs are under %q", tf.Name, repo)
	}
	bodies := map[int]string{}
	for _, task := range tf.Tasks {
		bodies[task.Issue] = task.Title + "\n" + task.Body
	}
	for issue, spec := range specs[repo] {
		body, ok := bodies[issue]
		if !ok {
			t.Errorf("spec for #%d, and no such task", issue)
			continue
		}
		for _, c := range spec.Cases {
			switch {
			case (c.Check == nil) == (c.Do == nil):
				t.Errorf("#%d %s needs a Check or a Do", issue, c.ID)
			case c.Source.Kind == "issue" && !strings.Contains(body, c.Source.Text):
				t.Errorf("#%d %s quotes %q, and the issue doesn't say it", issue, c.ID, c.Source.Text)
			case c.Source.Kind != "issue" && c.Source.Kind != "guard" && c.Source.Kind != "extension" || c.Source.Text == "":
				t.Errorf("#%d %s: source %+v", issue, c.ID, c.Source)
			}
		}
	}
}

// thisCheckout is the repo these tests run in, as a tree to grade.
func thisCheckout(t *testing.T) *tree {
	t.Helper()
	tr, err := newTree(filepath.Join("..", ".."), t.TempDir(), "here")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// This checkout includes every task's fix, so each case passes on an
// agentchat built here, unless later work changed what it tests. A check
// that expects the opposite fails with the reason.
func TestSpecRunsOnThisCheckout(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	tr := thisCheckout(t)
	ctx := context.Background()
	var cases []Case
	for issue, spec := range specs[""] {
		for _, c := range spec.Cases {
			if c.Changed == "" {
				c.ID = fmt.Sprintf("%d-%s", issue, c.ID)
				cases = append(cases, c)
			}
		}
	}
	for i, whys := range runCases(ctx, cases, []*tree{tr}, t.TempDir()) {
		if whys[0] != "" {
			t.Errorf("#%s: %s", cases[i].ID, whys[0])
		}
	}
	for issue, spec := range specs[""] {
		for _, f := range spec.Fuzz {
			if res := runFuzz(ctx, tr, f, 4, t.TempDir()); res.Fail > 0 {
				t.Errorf("#%d fuzz %s: %d of 4 seeds fail; seed %d: %s\n  input: %s", issue, f.ID, res.Fail, res.FirstSeed, res.First, res.Input)
			}
		}
	}
	wrong := spec661.Cases[0]
	wrong.Check = func(r Run) error { return allSource(r.Tool("helper", "echo"), "helper's echo", "nobody") }
	if why := runCase(ctx, tr, wrong, filepath.Join(t.TempDir(), "wrong")); !strings.Contains(why, `ToolSource "test", want "nobody"`) {
		t.Errorf("a wrong check: %q", why)
	}
}

// The exercise grades a worktree, and its report line has the score. A tree
// that doesn't build passes nothing, and spec.log says why.
func TestGradeSpec(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	ctx := context.Background()
	score, err := gradeSpec(ctx, Task{Issue: 661}, filepath.Join("..", ".."), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := (result{Issue: 661, Spec: score}).line(); !strings.Contains(got, " spec=10/10 (2 assumed) ") {
		t.Errorf("report line: %s", got)
	}

	broken, dir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(broken, "surfaces", "chat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if score, err = gradeSpec(ctx, Task{Issue: 661}, broken, dir); err != nil {
		t.Fatal(err)
	}
	if score.Pass != 0 || score.Total != 10 {
		t.Errorf("a tree that doesn't build scored %v", score)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "spec.log")); !strings.Contains(string(b), "build agentchat") {
		t.Errorf("spec.log = %q", b)
	}

	if score, err = gradeSpec(ctx, Task{Issue: 641}, broken, dir); score != nil || err != nil {
		t.Errorf("a task with no spec: %v, %v", score, err)
	}
	if got := total([]result{{Spec: &specScore{3, 4, 1}}, {}, {Spec: &specScore{5, 6, 0}}}); !strings.Contains(got, " spec=8/10 (1 assumed) ") {
		t.Errorf("total: %s", got)
	}
}

func TestSpecProblems(t *testing.T) {
	cases := []Case{
		{ID: "good-issue", Source: Issue("q")},
		{ID: "good-guard", Source: Guard("g")},
		{ID: "weak-issue", Source: Issue("q")},
		{ID: "broken-guard", Source: Guard("g")},
		{ID: "wrong-fix", Source: Issue("q")},
	}
	whys := [][]string{{"no", ""}, {"", ""}, {"", ""}, {"no", ""}, {"no", "no"}}
	want := []string{
		"weak-issue quotes the issue, and passes at base",
		"broken-guard is a guard, and fails at base: no",
		"wrong-fix fails at fix: no",
	}
	if got := specProblems(cases, whys); !slices.Equal(got, want) {
		t.Errorf("specProblems = %q\nwant %q", got, want)
	}
}

// A case with other configs passes when any one of them does, and reports
// the first config's failure when none does.
func TestCaseTriesItsOtherConfigs(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	tr := thisCheckout(t)
	c := Case{
		Config: `{"maxSteps": 1}`,
		Alt:    []string{`{"maxSteps": 2}`, `{"maxSteps": 5}`},
		Script: repeatEcho(4, echoHi),
		Check: func(r Run) error {
			if len(r.Requests) != 5 {
				return fmt.Errorf("%d requests", len(r.Requests))
			}
			return nil
		},
	}
	if why := runCase(context.Background(), tr, c, filepath.Join(t.TempDir(), "any")); why != "" {
		t.Errorf("the third config passes: %s", why)
	}
	c.Alt = c.Alt[:1]
	if why := runCase(context.Background(), tr, c, filepath.Join(t.TempDir(), "none")); why != "1 requests" {
		t.Errorf("no config passes: %q, want the first one's failure", why)
	}
}
