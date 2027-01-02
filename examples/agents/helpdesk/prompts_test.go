package helpdesk

import "testing"

func TestTheExercisePicksTasksAndAPrompt(t *testing.T) {
	x := &Exercise{Only: []int{5, 6}, Prompt: "minimal", Step: "+ refund procedure"}
	l, _, err := x.HardLadder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Cases) != 2 || l.Cases[0].Scenario.Name != "omar: "+hardTasks[4].say || l.Cases[1].Scenario.Name != "omar: "+hardTasks[5].say {
		t.Errorf("got %d cases, want tasks 5 and 6", len(l.Cases))
	}
	if hardSet.instructions != HardInstructions {
		t.Error("picking a prompt changed the shared task set")
	}
	for _, bad := range []*Exercise{{Only: []int{11}}, {Only: []int{0}}, {Prompt: "nope"}} {
		if _, _, err := bad.HardLadder(t.Context()); err == nil {
			t.Errorf("Only %v and Prompt %q were accepted", bad.Only, bad.Prompt)
		}
	}
}
