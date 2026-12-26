package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	cases := []struct {
		got, want string
		ok        bool
	}{
		{"test", "test", true},
		{"", "test", false},
		{"", "", true},
		{"x", "", false},
		{"x", "!", true},
		{"", "!", false},
		{"subagent:helper", "!test", true},
		{"test", "!test", false},
		{"booking_echo", "*echo", true},
		{"echo_x", "*echo", false},
		{"4", ">=4", true},
		{"3", ">=4", false},
		{"3", "<=3", true},
		{"", ">=0", false},
	}
	for _, c := range cases {
		if got := match(c.got, c.want); got != c.ok {
			t.Errorf("match(%q, %q) = %v, want %v", c.got, c.want, got, c.ok)
		}
	}
}

func TestExpectCheck(t *testing.T) {
	fs := parseFrames([]byte(strings.Join([]string{
		`{"kind":"sub-agent-event","payload":{"ToolSource":"test","SubAgent":{"Event":{"kind":"tool-begin","toolCall":{"name":"echo"}}}}}`,
		`{"kind":"sub-agent-event","payload":{"ToolSource":"","SubAgent":{"Event":{"kind":"tool-end","toolCall":{"name":"echo"}}}}}`,
		`{"kind":"model-request","payload":{"n":4,"toolMessages":1}}`,
		`not json`,
		`{"kind":"summary","payload":{"exitCode":0}}`,
	}, "\n")))
	if len(fs) != 4 {
		t.Fatalf("parsed %d frames, want 4", len(fs))
	}
	one, zero := 1, 0
	echo := map[string]string{"kind": "sub-agent-event", "payload.SubAgent.Event.toolCall.name": "echo"}
	cases := []struct {
		name string
		e    Expect
		fail string
	}{
		{"every pick must satisfy all", Expect{Where: echo, All: map[string]string{"payload.ToolSource": "test"}}, `payload.ToolSource "", want "test"`},
		{"all satisfied", Expect{Where: echo, All: map[string]string{"payload.ToolSource": "*"}}, ""},
		{"min", Expect{Where: map[string]string{"kind": "stuck"}}, "0 frames match, want at least 1"},
		{"max", Expect{Where: echo, Max: &one}, "2 frames match, want at most 1"},
		{"none", Expect{Where: echo, None: true}, "2 frames match, want none"},
		{"numbers", Expect{Where: map[string]string{"payload.n": ">=4"}, All: map[string]string{"payload.toolMessages": "1"}}, ""},
		{"exit", Expect{Exit: &one}, "exit code 0, want 1"},
		{"exit ok", Expect{Exit: &zero}, ""},
	}
	for _, c := range cases {
		got := c.e.check(fs)
		if c.fail == "" && got != "" || c.fail != "" && !strings.Contains(got, c.fail) {
			t.Errorf("%s: check = %q, want %q", c.name, got, c.fail)
		}
	}
}

// A case has to say where it comes from, so nobody adds a behavior the
// issue never asked for without saying who decided it.
func TestLoadSpecRefusesUnsourcedCases(t *testing.T) {
	cases := map[string]string{
		`{"id":"a","source":"issue","expect":[{"desc":"x"}]}`:     "quotes no sentence",
		`{"id":"a","source":"extension","expect":[{"desc":"x"}]}`: "says no why",
		`{"id":"a","source":"guess","expect":[{"desc":"x"}]}`:     "want issue, guard or extension",
		`{"id":"a","source":"guard"}`:                             "expects nothing",
	}
	for c, want := range cases {
		p := filepath.Join(t.TempDir(), "spec.json")
		os.WriteFile(p, []byte(`{"issue":1,"cases":[`+c+`]}`), 0o644)
		if _, err := loadSpec(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", c, err, want)
		}
	}
}

func TestSpecFilesLoad(t *testing.T) {
	tf, err := loadTasks("tasks/chakra.json")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, task := range tf.Tasks {
		if task.Spec == "" {
			continue
		}
		s, err := loadSpec(tf.path(task.Spec))
		if err != nil {
			t.Error(err)
			continue
		}
		if s.Issue != task.Issue {
			t.Errorf("%s: issue %d, want %d", task.Spec, s.Issue, task.Issue)
		}
		n++
	}
	if n == 0 {
		t.Error("no task has a spec")
	}
}

// This checkout includes #661's fix, so its spec cases pass on an agentchat
// built here, and a case that expects the opposite fails with the reason.
func TestSpecRunsOnThisCheckout(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	bin, err := buildAgentchat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr := &tree{Label: "here", Agentchat: bin}
	spec, err := loadSpec("tasks/testdata/specs/661.json")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SpecCase{}
	for _, c := range spec.Cases {
		byID[c.ID] = c
	}
	for _, id := range []string{"subagent-tool-source", "main-subagent-source-ids-repeat", "stuck-collapse-switch"} {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("661.json has no case %s", id)
		}
		if r := runCase(context.Background(), tr, c, t.TempDir()); r.Fail != "" {
			t.Errorf("%s: %s (frames in %s)", id, r.Fail, r.Log)
		}
	}
	wrong := byID["subagent-tool-source"]
	wrong.Expect = []Expect{{Desc: "wrong on purpose", Where: wrong.Expect[0].Where, All: map[string]string{"payload.ToolSource": "nobody"}}}
	r := runCase(context.Background(), tr, wrong, t.TempDir())
	if !strings.Contains(r.Fail, `payload.ToolSource "test", want "nobody"`) {
		t.Errorf("a wrong expectation: Fail = %q", r.Fail)
	}
}
