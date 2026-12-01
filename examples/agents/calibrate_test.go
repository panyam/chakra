package agents

import (
	"context"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// make calibrate runs an agent's step K times per case and prints pass@1
// and pass@k (#385). The stand-in answers the same way every time, so its
// pass@4 equals its pass@1.
func TestCalibrateGivesPassAtKPerModel(t *testing.T) {
	a, err := Find("wordprob")
	if err != nil {
		t.Fatal(err)
	}
	c, err := common.Calibrate(context.Background(), a, "", common.Model{Provider: a.Scripted(), Name: "scripted"}, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Step != "bare" || c.K != 4 || len(c.Report.Cases) != 200 {
		t.Fatalf("calibration = step %q, k %d, %d case runs; want bare, 4, 200", c.Step, c.K, len(c.Report.Cases))
	}
	table := common.CalibrationTable([]common.Calibration{c})
	for _, want := range []string{"pass@1", "pass@4", "scripted", "0.50", "always", "sometimes", "never", "cut"} {
		if !strings.Contains(table, want) {
			t.Errorf("the table lacks %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "pass@16") {
		t.Errorf("K=4 shouldn't show pass@16:\n%s", table)
	}
}

func TestCalibrateNamesAStepTheLadderLacks(t *testing.T) {
	a, _ := Find("calc")
	_, err := common.Calibrate(context.Background(), a, "+ nope", common.Model{Provider: a.Scripted(), Name: "scripted"}, 2, nil)
	if err == nil || !strings.Contains(err.Error(), `no step "+ nope"`) || !strings.Contains(err.Error(), "+ calc tool") {
		t.Errorf("err = %v", err)
	}
}

// Calibrating a later step applies the steps before it: calc's tool step
// passes all six, which the first step alone can't.
func TestCalibratingALaterStepAppliesTheStepsBefore(t *testing.T) {
	a, _ := Find("calc")
	c, err := common.Calibrate(context.Background(), a, "+ calc tool", common.Model{Provider: a.Scripted(), Name: "scripted"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Report.Passed != 6 {
		t.Errorf("calc's tool step passed %d, want 6", c.Report.Passed)
	}
}

// The table counts the cases passed in every run, in some and in none, and
// the runs cut off by the token cap, so a never-solved case can be told
// apart from a cut-off one (#444).
func TestTheCalibrationTableCountsAlwaysSometimesNeverAndCut(t *testing.T) {
	run := func(name string, run int, pass bool, finish string) eval.CaseReport {
		return eval.CaseReport{Case: name, Run: run, Pass: pass, FinishReason: finish}
	}
	c := common.Calibration{Model: "m", Step: "bare", K: 2, Report: eval.SuiteReport{Cases: []eval.CaseReport{
		run("a", 0, true, "stop"), run("b", 0, true, "stop"), run("c", 0, false, "length"), run("d", 0, false, "stop"),
		run("a", 1, true, "stop"), run("b", 1, false, "max_tokens"), run("c", 1, false, "length"), run("d", 1, false, "stop"),
	}}}
	lines := strings.Split(strings.TrimSpace(common.CalibrationTable([]common.Calibration{c})), "\n")
	head, row := strings.Fields(lines[0]), strings.Fields(lines[1])
	want := map[string]string{"always": "1", "sometimes": "1", "never": "2", "cut": "3"}
	for i, h := range head {
		if w, ok := want[h]; ok && row[i] != w {
			t.Errorf("%s = %s, want %s\n%s", h, row[i], w, strings.Join(lines, "\n"))
		}
		delete(want, h)
	}
	for h := range want {
		if h == "always" || h == "sometimes" || h == "never" || h == "cut" {
			t.Errorf("the table has no %s column:\n%s", h, strings.Join(lines, "\n"))
		}
	}
}

// A step's Driver carries on to the steps after it, in a calibration as in
// the exercise. wordprob's checked steps run under the vote, which fixes
// the misreads the calc tool can't, so the scripted model passes all 50.
func TestCalibratingAStepKeepsAnEarlierStepsDriver(t *testing.T) {
	a, _ := Find("wordprob")
	c, err := common.Calibrate(context.Background(), a, "+ checked steps", common.Model{Provider: a.Scripted(), Name: "scripted"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Report.Passed != 50 {
		t.Errorf("checked steps passed %d, want 50 under the vote", c.Report.Passed)
	}
}
