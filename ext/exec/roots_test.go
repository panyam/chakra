package exec

import (
	"slices"
	"sync"
	"testing"
)

func rootsSource(t *testing.T) (*Source, *stubSandbox) {
	t.Helper()
	sb := &stubSandbox{name: "stub"}
	return mustSource(t, Config{Roots: []string{workspace(t)}, Shell: &ShellConfig{Rules: testRules}, Sandbox: sb}), sb
}

func TestAddRootAdmitsAWorkdirAndAWritePath(t *testing.T) {
	src, sb := rootsSource(t)
	sib := workspace(t)
	args := map[string]any{"command": helperArgv(t, "echo", "hi"), "workdir": sib}

	if out, res := callAll(t, src, args); !res.IsError {
		t.Fatalf("workdir outside the roots ran before AddRoot: %q", out)
	}
	if err := src.AddRoot(sib); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if out, res := callAll(t, src, args); res.IsError {
		t.Fatalf("workdir in the added root refused: %q", out)
	}
	if sb.seen.Dir != sib {
		t.Errorf("Policy.Dir = %q, want %q", sb.seen.Dir, sib)
	}
	if !slices.Contains(sb.seen.Write, sib) {
		t.Errorf("Policy.Write = %v, want it to include %s", sb.seen.Write, sib)
	}
}

func TestRemoveRootUndoesAddRootInExec(t *testing.T) {
	src, sb := rootsSource(t)
	sib := workspace(t)
	if err := src.AddRoot(sib); err != nil {
		t.Fatal(err)
	}
	if err := src.RemoveRoot(sib); err != nil {
		t.Fatalf("RemoveRoot: %v", err)
	}
	if out, res := callAll(t, src, map[string]any{"command": helperArgv(t, "echo", "hi"), "workdir": sib}); !res.IsError {
		t.Fatalf("workdir in a removed root ran: %q", out)
	}
	callAll(t, src, map[string]any{"command": helperArgv(t, "echo", "hi")})
	if slices.Contains(sb.seen.Write, sib) {
		t.Errorf("Policy.Write = %v still includes the removed root", sb.seen.Write)
	}
}

func TestExecAddRootTwiceKeepsOneRoot(t *testing.T) {
	src, _ := rootsSource(t)
	sib := workspace(t)
	for range 2 {
		if err := src.AddRoot(sib); err != nil {
			t.Fatal(err)
		}
	}
	if got := src.rootList(); len(got) != 2 {
		t.Fatalf("roots = %v, want 2", got)
	}
	if n := len(slices.DeleteFunc(slices.Clone(src.writeList()), func(w string) bool { return w != sib })); n != 1 {
		t.Fatalf("write list has %s %d times, want 1", sib, n)
	}
}

func TestExecRemoveRootRefusesAConfiguredRoot(t *testing.T) {
	src, _ := rootsSource(t)
	if err := src.RemoveRoot(src.rootList()[0]); err == nil {
		t.Fatal("RemoveRoot on the configured root succeeded")
	}
}

// Run under -race. A shell call reads the roots and the write list while
// /add-dir changes them.
func TestExecAddRootDuringCalls(t *testing.T) {
	src := mustSource(t, Config{Roots: []string{workspace(t)}, Shell: &ShellConfig{Rules: testRules}, Sandbox: recordingSandbox{new(int)}})
	sibs := []string{workspace(t), workspace(t)}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 5 {
			callAll(t, src, map[string]any{"command": helperArgv(t, "echo", "hi")})
		}
	})
	wg.Go(func() {
		for _, d := range sibs {
			if err := src.AddRoot(d); err != nil {
				t.Errorf("AddRoot: %v", err)
			}
		}
		if err := src.RemoveRoot(sibs[0]); err != nil {
			t.Errorf("RemoveRoot: %v", err)
		}
	})
	wg.Wait()
	if got := src.rootList(); len(got) != 2 {
		t.Fatalf("roots = %v, want 2", got)
	}
}
