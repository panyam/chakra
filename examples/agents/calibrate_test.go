package agents

import (
	"context"
	"strings"
	"testing"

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
	for _, want := range []string{"pass@1", "pass@4", "scripted", "0.50"} {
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
