package main

import (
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
