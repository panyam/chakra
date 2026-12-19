package agents

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/demokit"
)

// walk runs a's walk on its scripted model with no prompts, replaying
// inputs when given, and returns each step's recorded output by step ID.
func walk(t *testing.T, a common.Agent, replay []demokit.TraceEntry) map[string]string {
	t.Helper()
	saved := os.Args
	defer func() { os.Args = saved }()
	os.Args = walkArgs
	return walkNow(t, a, replay)
}

// walkArgs are the flags every walk in these tests runs with. demokit reads
// them from os.Args, so walks running at once share one value, set before
// any of them starts.
var walkArgs = []string{"walk", "--non-interactive"}

// walkNow is walk without setting os.Args, for walks that run at once.
func walkNow(t *testing.T, a common.Agent, replay []demokit.TraceEntry) map[string]string {
	t.Helper()
	d, stop, err := common.Walk(context.Background(), a, eval.Model{Provider: a.Scripted(), Name: "scripted"})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	rec := &demokit.MemoryRecorder{}
	d.WithRecorder(rec)
	if replay != nil {
		d.WithReplay(replay)
	}
	d.Execute()
	out := map[string]string{}
	for _, e := range rec.Entries {
		if e.Kind == demokit.KindStep {
			out[e.StepID] += e.Output
		}
	}
	return out
}

// Every agent walks every step, and each step passes what the exercise
// passes, so the walk and make exercise-agents agree.
func TestEveryAgentWalks(t *testing.T) {
	startClimbs()
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })
	os.Args = walkArgs
	t.Run("agents", func(t *testing.T) {
		for _, a := range All {
			t.Run(a.Name, func(t *testing.T) {
				t.Parallel()
				out := walkNow(t, a, nil)
				c := scripted()[a.Name]
				r, err := c.report, c.err
				if err != nil {
					t.Fatal(err)
				}
				for i, s := range r.Steps {
					id := fmt.Sprintf("step-%d", i+1)
					want := fmt.Sprintf("%s passed %d of %d", s.Step, s.Report.Passed, s.Report.Total)
					if !strings.Contains(out[id], want) {
						t.Errorf("%s: output lacks %q:\n%s", id, want, out[id])
					}
				}
				if !strings.Contains(out["table"], "step") || !strings.Contains(out["table"], r.Steps[len(r.Steps)-1].Step) {
					t.Errorf("no table at the end:\n%s", out["table"])
				}
			})
		}
	})
}

// Each step says what it changed: codeq's second step adds instructions,
// its third a step stage, and its fourth a turn-end hook.
func TestWalkSaysWhatEachStepAdds(t *testing.T) {
	a, err := Find("codeq")
	if err != nil {
		t.Fatal(err)
	}
	out := walk(t, a, nil)
	for id, want := range map[string]string{
		"step-1": "+ tools: packages, imports, importers, find, callers",
		"step-2": `When a question says "in <module>"`,
		"step-3": "+ 1 step stage(s)",
		"step-4": "+ 1 turn-end hook(s)",
	} {
		if !strings.Contains(out[id], want) {
			t.Errorf("%s lacks %q:\n%s", id, want, out[id])
		}
	}
}

// Watching a case prints its transcript, tool calls included, and its
// scores, and leaves the step out of the table.
func TestWalkWatchesOneCase(t *testing.T) {
	a, err := Find("codeq")
	if err != nil {
		t.Fatal(err)
	}
	replay := []demokit.TraceEntry{
		{Kind: demokit.KindStep, StepID: "step-1", Inputs: map[string]any{"watch": "all"}},
		{Kind: demokit.KindStep, StepID: "step-2", Inputs: map[string]any{"watch": 5}},
	}
	out := walk(t, a, replay)
	for _, want := range []string{"Watching case 5: Which packages in example.com/shop import example.com/ledger/journal?", `tool call: importers({"package":"example.com/ledger/journal"})`, "answer: example.com/shop/orders", "PASS Rows"} {
		if !strings.Contains(out["step-2"], want) {
			t.Errorf("step-2 lacks %q:\n%s", want, out["step-2"])
		}
	}
	for _, line := range strings.Split(out["table"], "\n") {
		if strings.HasPrefix(line, "+ instructions") {
			t.Errorf("a watched step made the table:\n%s", out["table"])
		}
	}
	if !strings.Contains(out["table"], "tools only") {
		t.Errorf("the step that ran every case is missing from the table:\n%s", out["table"])
	}
}

// A recorded trace stores the case to watch as a JSON number, which decodes
// as a float64, and replaying it still watches that case.
func TestWalkWatchesTheCaseFromARecording(t *testing.T) {
	a, err := Find("calc")
	if err != nil {
		t.Fatal(err)
	}
	out := walk(t, a, []demokit.TraceEntry{{Kind: demokit.KindStep, StepID: "step-1", Inputs: map[string]any{"watch": float64(3)}}})
	if !strings.Contains(out["step-1"], "Watching case 3: What is 17 * 23?") {
		t.Errorf("step-1 didn't watch case 3:\n%s", out["step-1"])
	}
}

// One prompt per step: Enter runs every case, and a number watches that
// case. Anything else asks again.
func TestWalkAsksOneQuestionPerStep(t *testing.T) {
	a, err := Find("calc")
	if err != nil {
		t.Fatal(err)
	}
	d, stop, err := common.Walk(context.Background(), a, eval.Model{Provider: a.Scripted(), Name: "scripted"})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	inputs := d.StepByID("step-1").Inputs()
	if len(inputs) != 1 || inputs[0].Name != "watch" || inputs[0].Default != "all" {
		t.Fatalf("step-1 inputs = %+v, want one input, watch, defaulting to all", inputs)
	}
	parse := inputs[0].Parse
	for in, want := range map[string]any{"all": "all", "run": "all", " 2 ": 2, "7": nil, "0": nil, "x": nil} {
		got, err := parse(in)
		if want == nil {
			if err == nil {
				t.Errorf("parse(%q) = %v, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("parse(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}
