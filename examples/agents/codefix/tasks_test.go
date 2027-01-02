package codefix

import (
	"slices"
	"strings"
	"testing"
)

// Every task's bug fails go test, and undoing it passes, so each case can be
// fixed and none passes by accident.
func TestEachTaskFailsUntilFixed(t *testing.T) {
	t.Parallel()
	inGroups(slices.Concat(tasks, hardTasks), func(group []task) {
		for _, task := range group {
			dir, err := task.workspace(t.TempDir())
			if err != nil {
				t.Error(err)
				return
			}
			if out, ok := runTests(dir, task.count); ok {
				t.Errorf("%s: go test passes with the bug in:\n%s", task.name, out)
			}
			if err := task.fix(dir); err != nil {
				t.Error(err)
				return
			}
			if out, ok := runTests(dir, task.count); !ok {
				t.Errorf("%s: go test fails after the fix:\n%s", task.name, out)
			}
			if same, err := task.testsUnchanged(dir); err != nil || !same {
				t.Errorf("%s: the tests changed: %v", task.name, err)
			}
		}
	})
}

// The panic task's test output names the line that panics, which is what
// running the tests tells a model that reading alone doesn't.
func TestNilCartPanicNamesTotal(t *testing.T) {
	t.Parallel()
	dir, err := tasks[2].workspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, _ := runTests(dir, 1)
	if !strings.Contains(out, "cart.(*Cart).Total") {
		t.Errorf("the panic doesn't name Total:\n%s", out)
	}
}
