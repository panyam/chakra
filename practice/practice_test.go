package practice_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

type outcome struct {
	res practice.Result
	err error
}

var (
	pass = outcome{res: practice.Result{OK: true}}
	fail = outcome{res: practice.Result{Report: "TestTotal: got 9, want 10"}}
)

// script returns a check that gives each outcome in turn and repeats the
// last, with a count of its runs.
func script(outs ...outcome) (practice.Check, *int) {
	n := 0
	return func(context.Context, agent.TurnEndInfo) (practice.Result, error) {
		o := outs[min(n, len(outs)-1)]
		n++
		return o.res, o.err
	}, &n
}

func run(t *testing.T, ctx context.Context, maxSteps int, p practice.Practice) (*agent.TurnResult, error) {
	t.Helper()
	h, err := p.Hook()
	if err != nil {
		t.Fatal(err)
	}
	var turns []chakratest.StubTurn
	for range 10 {
		turns = append(turns, chakratest.StubTurn{Text: "done"})
	}
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: chakratest.NewStubProvider(turns...), TurnEnd: []agent.TurnEndHook{h}, MaxSteps: maxSteps})
	if err != nil {
		t.Fatal(err)
	}
	return r.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: "fix it"}}, func(agent.Event) {})
}

func TestPracticeOutcomes(t *testing.T) {
	missing := outcome{err: errors.New("no such program: gotest")}
	for _, tc := range []struct {
		name       string
		outs       []outcome
		p          practice.Practice
		maxSteps   int
		steps      int
		unverified string
	}{
		{name: "a passing check accepts", outs: []outcome{pass}, steps: 1},
		{name: "a failing check sends the model back", outs: []outcome{fail, pass}, steps: 2},
		{name: "it stops refusing at the default limit", outs: []outcome{fail}, steps: 4, unverified: "tests still failed after 3 refusals\nTestTotal: got 9, want 10"},
		{name: "and at its own limit", outs: []outcome{fail}, p: practice.Practice{MaxRefusals: 1}, steps: 2, unverified: "tests still failed after 1 refusal\nTestTotal: got 9, want 10"},
		{name: "the last step is accepted with a mark", outs: []outcome{fail}, maxSteps: 2, steps: 2, unverified: "tests failed on the turn's last step\nTestTotal: got 9, want 10"},
		{name: "report never refuses", outs: []outcome{fail}, p: practice.Practice{OnFail: practice.Report}, steps: 1, unverified: "tests failed\nTestTotal: got 9, want 10"},
		{name: "a check that couldn't run doesn't refuse", outs: []outcome{missing}, steps: 1, unverified: "tests couldn't run: no such program: gotest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.p.Name = "tests"
			tc.p.Check, _ = script(tc.outs...)
			res, err := run(t, context.Background(), tc.maxSteps, tc.p)
			if err != nil {
				t.Fatal(err)
			}
			if res.Steps != tc.steps || res.Text != "done" {
				t.Errorf("steps = %d, text %q, want %d steps", res.Steps, res.Text, tc.steps)
			}
			if got := strings.Join(res.Unverified, "|"); got != tc.unverified {
				t.Errorf("unverified = %q, want %q", got, tc.unverified)
			}
		})
	}
}

func TestRefusalTellsTheModelWhatFailed(t *testing.T) {
	check, _ := script(fail, pass)
	res, err := run(t, context.Background(), 0, practice.Practice{Name: "tests", Check: check})
	if err != nil {
		t.Fatal(err)
	}
	want := "[tests] failed (1 of 3). Fix it, then answer again.\nTestTotal: got 9, want 10"
	if len(res.Messages) != 3 || res.Messages[1].Role != agent.RoleSystem || res.Messages[1].Text != want {
		t.Errorf("messages = %+v", res.Messages)
	}
}

// The hook counts refusals from the turn's own record, so a second turn on the
// same hook starts from zero.
func TestRefusalsStartOverEachTurn(t *testing.T) {
	check, _ := script(fail, pass, fail, pass)
	p := practice.Practice{Name: "tests", Check: check, MaxRefusals: 1}
	for turn := range 2 {
		res, err := run(t, context.Background(), 0, p)
		if err != nil || res.Steps != 2 || len(res.Unverified) != 0 {
			t.Fatalf("turn %d: %+v %v", turn, res, err)
		}
	}
}

func TestACancelledTurnIsNotAnUnverifiedAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := practice.Practice{Name: "tests", Check: func(context.Context, agent.TurnEndInfo) (practice.Result, error) {
		cancel()
		return practice.Result{}, errors.New("killed")
	}}
	if _, err := run(t, ctx, 0, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestIfChanged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changed bool
		err     error
		runs    int
	}{
		{"nothing changed", false, nil, 0},
		{"something changed", true, nil, 1},
		{"can't tell", false, errors.New("not a git repository"), 1},
	} {
		check, runs := script(fail)
		res, err := practice.IfChanged(func(context.Context) (bool, error) { return tc.changed, tc.err }, check)(context.Background(), agent.TurnEndInfo{})
		if err != nil || *runs != tc.runs || res.OK != (tc.runs == 0) {
			t.Errorf("%s: ran %d times, %+v %v", tc.name, *runs, res, err)
		}
	}
}

func TestBuild(t *testing.T) {
	kinds := practice.Kinds{"says": func(with core.RawJSON) (practice.Check, error) {
		var w struct {
			Word string `json:"word"`
		}
		if err := practice.DecodeWith(with, &w); err != nil {
			return nil, err
		}
		return func(_ context.Context, info agent.TurnEndInfo) (practice.Result, error) {
			return practice.Result{OK: strings.Contains(info.Text, w.Word)}, nil
		}, nil
	}}
	build := func(src string) ([]practice.Practice, error) {
		var specs []practice.Spec
		if err := json.Unmarshal([]byte(src), &specs); err != nil {
			t.Fatal(err)
		}
		return kinds.Build(specs)
	}
	ps, err := build(`[{"name":"a","kind":"says","when":"turn_end","with":{"word":"done"},"onFail":"report","maxRefusals":2,"prompt":"Say done."}]`)
	if err != nil || len(ps) != 1 || ps[0].Name != "a" || ps[0].OnFail != practice.Report || ps[0].MaxRefusals != 2 || ps[0].Prompt != "Say done." {
		t.Fatalf("%+v %v", ps, err)
	}
	if res, _ := ps[0].Check(context.Background(), agent.TurnEndInfo{Text: "done"}); !res.OK {
		t.Error("the check didn't get its settings")
	}
	if ps, err := build(`[{"name":"a","off":true},{"name":"b","kind":"says"}]`); err != nil || len(ps) != 1 || ps[0].Name != "b" {
		t.Errorf("an entry that is off: %+v %v", ps, err)
	}
	for src, want := range map[string]string{
		`[{"kind":"says"}]`: "practices[0]: name is required",
		`[{"name":"a","kind":"says"},{"name":"a","kind":"says"}]`: `"a" is listed twice`,
		`[{"name":"a","kind":"sings"}]`:                           `kind "sings": use one of "says"`,
		`[{"name":"a","kind":"says","when":"turn_start"}]`:        `when "turn_start"`,
		`[{"name":"a","kind":"says","onFail":"explode"}]`:         `onFail "explode"`,
		`[{"name":"a","kind":"says","maxRefusals":-1}]`:           "can't be negative",
		`[{"name":"a","kind":"says","with":{"wrod":"done"}}]`:     `unknown field "wrod"`,
		`[{"name":"[a]","kind":"says"}]`:                          "brackets",
	} {
		if _, err := build(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", src, err, want)
		}
	}
}
