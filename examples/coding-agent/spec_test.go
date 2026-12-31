package main

import (
	"context"
	"fmt"
	"math/rand/v2"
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

// A seed gives the same script every time, and the tool-source fuzzer
// soon makes a child reuse its parent's call id.
func TestFuzzersAreSeeded(t *testing.T) {
	for _, f := range spec661.Fuzz {
		gen := func(seed uint64) string {
			cfg, s := f.Gen(rand.New(rand.NewPCG(seed, 0)))
			return cfg + describe(s)
		}
		if gen(7) != gen(7) {
			t.Errorf("%s: seed 7 gives two scripts", f.ID)
		}
		if gen(7) == gen(8) && gen(8) == gen(9) {
			t.Errorf("%s: seeds 7 to 9 give one script", f.ID)
		}
	}
	collide := false
	for seed := range 30 {
		_, s := spec661.Fuzz[0].Gen(rand.New(rand.NewPCG(uint64(seed), 0)))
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
	tf, err := loadTasks("tasks/chakra.json")
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[int]string{}
	for _, task := range tf.Tasks {
		bodies[task.Issue] = task.Body
	}
	for issue, spec := range specs {
		body, ok := bodies[issue]
		if !ok {
			t.Errorf("spec for #%d, and no such task", issue)
			continue
		}
		for _, c := range spec.Cases {
			switch {
			case c.Check == nil:
				t.Errorf("#%d %s has no check", issue, c.ID)
			case c.Source.Kind == "issue" && !strings.Contains(body, c.Source.Text):
				t.Errorf("#%d %s quotes %q, and the issue doesn't say it", issue, c.ID, c.Source.Text)
			case c.Source.Kind != "issue" && c.Source.Kind != "guard" && c.Source.Kind != "extension" || c.Source.Text == "":
				t.Errorf("#%d %s: source %+v", issue, c.ID, c.Source)
			}
		}
	}
}

// This checkout includes every task's fix, so each case passes on an
// agentchat built here, unless later work changed what it tests. A check
// that expects the opposite fails with the reason.
func TestSpecRunsOnThisCheckout(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	bin, err := buildAgentchat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := &tree{Label: "here", Agentchat: bin}
	ctx := context.Background()
	for issue, spec := range specs {
		cases := slices.DeleteFunc(slices.Clone(spec.Cases), func(c Case) bool { return c.Changed != "" })
		for i, whys := range runCases(ctx, cases, []*tree{tr}, t.TempDir()) {
			if whys[0] != "" {
				t.Errorf("#%d %s: %s", issue, cases[i].ID, whys[0])
			}
		}
		for _, f := range spec.Fuzz {
			if res := runFuzz(ctx, tr, f, 4, t.TempDir()); res.Fail > 0 {
				t.Errorf("#%d fuzz %s: %d of 4 seeds fail; seed %d: %s\n  script: %s", issue, f.ID, res.Fail, res.FirstSeed, res.First, res.Script)
			}
		}
	}
	wrong := spec661.Cases[0]
	wrong.Check = func(r Run) error { return allSource(r.Tool("helper", "echo"), "helper's echo", "nobody") }
	if why := runCase(ctx, tr, wrong, filepath.Join(t.TempDir(), "wrong")); !strings.Contains(why, `ToolSource "test", want "nobody"`) {
		t.Errorf("a wrong check: %q", why)
	}
}

// A case with other configs passes when any one of them does, and reports
// the first config's failure when none does.
func TestCaseTriesItsOtherConfigs(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	bin, err := buildAgentchat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := &tree{Label: "here", Agentchat: bin}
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
