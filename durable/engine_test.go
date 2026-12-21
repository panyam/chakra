package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// calls counts how many times each step's function ran, across engines.
type calls struct {
	mu sync.Mutex
	n  map[string]int
}

func newCalls() *calls { return &calls{n: map[string]int{}} }

func (c *calls) hit(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[name]++
}

func (c *calls) get(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[name]
}

func val(c *calls, name string, v int) func(context.Context) (int, error) {
	return func(context.Context) (int, error) { c.hit(name); return v, nil }
}

// crashAt returns a context whose cancel the named step calls, standing in
// for the process dying inside that step.
func crashAt(c *calls, name string, cancel context.CancelFunc) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) {
		c.hit(name)
		cancel()
		return 0, ctx.Err()
	}
}

func TestRestartSkipsFinishedSteps(t *testing.T) {
	store := NewMemoryJournal()
	c := newCalls()
	crash := true
	wf := func(cancel context.CancelFunc) Workflow {
		return func(ctx context.Context, x *Exec) (any, error) {
			a, err := Step(ctx, x, "a", val(c, "a", 1))
			if err != nil {
				return nil, err
			}
			b, err := Step(ctx, x, "b", val(c, "b", 2))
			if err != nil {
				return nil, err
			}
			third := val(c, "c", 3)
			if crash {
				third = crashAt(c, "c", cancel)
			}
			cc, err := Step(ctx, x, "c", third)
			if err != nil {
				return nil, err
			}
			return a + b + cc, nil
		}
	}

	ctx1, cancel := context.WithCancel(context.Background())
	first := New(store)
	first.Register("sum", "v1", wf(cancel))
	if _, err := first.Start(ctx1, "w1", "sum", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start with a crash in c = %v, want context.Canceled", err)
	}

	crash = false
	second := New(store)
	second.Register("sum", "v1", wf(nil))
	st, err := second.Resume(context.Background(), "w1")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateDone || string(st.Output) != "6" {
		t.Fatalf("status = %+v, want done with 6", st)
	}
	if c.get("a") != 1 || c.get("b") != 1 || c.get("c") != 2 {
		t.Fatalf("calls a=%d b=%d c=%d, want 1 1 2", c.get("a"), c.get("b"), c.get("c"))
	}
}

type approval struct{ By string }

func refundFlow(c *calls) Workflow {
	return func(ctx context.Context, x *Exec) (any, error) {
		if _, err := Step(ctx, x, "eligible", val(c, "eligible", 1)); err != nil {
			return nil, err
		}
		ap, err := Await[approval](x, "manager")
		if err != nil {
			return nil, err
		}
		if _, err := Step(ctx, x, "refund", val(c, "refund", 1)); err != nil {
			return nil, err
		}
		return "refunded, approved by " + ap.By, nil
	}
}

func TestAwaitSuspendsUntilSignalled(t *testing.T) {
	ctx := context.Background()
	c := newCalls()
	e := New(NewMemoryJournal())
	e.Register("refund", "v1", refundFlow(c))

	st, err := e.Start(ctx, "order-1182", "refund", nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateWaiting || len(st.Waiting) != 1 || st.Waiting[0] != "manager" {
		t.Fatalf("status = %+v, want waiting on manager", st)
	}
	if c.get("refund") != 0 {
		t.Fatal("refund ran before the approval")
	}

	if err := e.Signal(ctx, "order-1182", "manager", approval{By: "dana"}); err != nil {
		t.Fatal(err)
	}
	st, err = e.Resume(ctx, "order-1182")
	if err != nil {
		t.Fatal(err)
	}
	var out string
	json.Unmarshal(st.Output, &out)
	if st.State != StateDone || out != "refunded, approved by dana" {
		t.Fatalf("status = %+v, want done", st)
	}
	if c.get("eligible") != 1 || c.get("refund") != 1 {
		t.Fatalf("calls eligible=%d refund=%d, want 1 1", c.get("eligible"), c.get("refund"))
	}

	again, err := e.Resume(ctx, "order-1182")
	if err != nil || again.State != StateDone || string(again.Output) != string(st.Output) || c.get("refund") != 1 {
		t.Fatalf("resuming a finished workflow = %+v, %v, refund calls %d", again, err, c.get("refund"))
	}
}

// A signal that arrives while the workflow runs is kept, and the step that
// was running when it arrived still records.
func TestSignalDuringARunIsKept(t *testing.T) {
	ctx := context.Background()
	e := New(NewMemoryJournal())
	e.Register("refund", "v1", func(ctx context.Context, x *Exec) (any, error) {
		if _, err := Step(ctx, x, "check", func(ctx context.Context) (int, error) {
			return 1, e.Signal(ctx, x.ID(), "manager", approval{By: "lee"})
		}); err != nil {
			return nil, err
		}
		ap, err := Await[approval](x, "manager")
		if err != nil {
			return nil, err
		}
		return ap.By, nil
	})
	st, err := e.Start(ctx, "w", "refund", nil)
	if err != nil || st.State != StateDone || string(st.Output) != `"lee"` {
		t.Fatalf("status = %+v, %v; want done with lee", st, err)
	}
}

func TestAStepNameUsedTwiceFails(t *testing.T) {
	ctx := context.Background()
	e := New(NewMemoryJournal())
	e.Register("w", "v1", func(ctx context.Context, x *Exec) (any, error) {
		Step(ctx, x, "s", val(newCalls(), "s", 1))
		return Step(ctx, x, "s", val(newCalls(), "s", 2))
	})
	st, err := e.Start(ctx, "w", "w", nil)
	if err != nil || st.State != StateFailed {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if want := fmt.Sprintf("%v: %q", ErrDuplicateStep, "s"); st.Error != want {
		t.Fatalf("error = %q, want %q", st.Error, want)
	}
}

func TestResumeOnANewVersionIsRefused(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	old := New(store)
	old.Register("refund", "v1", refundFlow(newCalls()))
	if _, err := old.Start(ctx, "w", "refund", nil); err != nil {
		t.Fatal(err)
	}
	deployed := New(store)
	deployed.Register("refund", "v2", refundFlow(newCalls()))
	if _, err := deployed.Resume(ctx, "w"); !errors.Is(err, ErrVersion) {
		t.Fatalf("Resume on v2 = %v, want ErrVersion", err)
	}
}

func TestResumeOfAnUnregisteredWorkflowFails(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	e := New(store)
	e.Register("refund", "v1", refundFlow(newCalls()))
	e.Start(ctx, "w", "refund", nil)
	if _, err := New(store).Resume(ctx, "w"); !errors.Is(err, ErrUnknownWorkflow) {
		t.Fatalf("Resume with nothing registered = %v, want ErrUnknownWorkflow", err)
	}
	if _, err := e.Resume(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Resume(missing) = %v, want ErrNotFound", err)
	}
}

func TestChangedStepsAreNondeterministic(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	steps := func(names ...string) Workflow {
		return func(ctx context.Context, x *Exec) (any, error) {
			for _, n := range names {
				if _, err := Step(ctx, x, n, val(newCalls(), n, 1)); err != nil {
					return nil, err
				}
			}
			return Await[int](x, "go")
		}
	}
	first := New(store)
	first.Register("w", "v1", steps("a", "b"))
	if _, err := first.Start(ctx, "id", "w", nil); err != nil {
		t.Fatal(err)
	}
	store.Append(ctx, AppendRequest{ID: "id", After: 3, Entries: []Entry{{Seq: 3, Kind: EntrySignal, Name: "go", Value: json.RawMessage(`1`)}}})
	edited := New(store)
	edited.Register("w", "v1", steps("a", "x"))
	if _, err := edited.Resume(ctx, "id"); !errors.Is(err, ErrNondeterministic) {
		t.Fatalf("Resume with b renamed to x = %v, want ErrNondeterministic", err)
	}
}

func TestStartTwiceIsErrExists(t *testing.T) {
	ctx := context.Background()
	e := New(NewMemoryJournal())
	e.Register("refund", "v1", refundFlow(newCalls()))
	e.Start(ctx, "w", "refund", nil)
	if _, err := e.Start(ctx, "w", "refund", nil); !errors.Is(err, ErrExists) {
		t.Fatalf("second Start = %v, want ErrExists", err)
	}
}

func TestARecordedFailureReplaysWithoutRunning(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	c := newCalls()
	wf := func(ctx context.Context, x *Exec) (any, error) {
		_, err := Step(ctx, x, "charge", func(context.Context) (int, error) {
			c.hit("charge")
			return 0, errors.New("card declined")
		})
		var se *StepError
		if errors.As(err, &se) && se.Msg == "card declined" {
			return Await[int](x, "retry")
		}
		return nil, fmt.Errorf("want a StepError, got %v", err)
	}
	e := New(store)
	e.Register("pay", "v1", wf)
	if st, err := e.Start(ctx, "w", "pay", nil); err != nil || st.State != StateWaiting {
		t.Fatalf("Start = %+v, %v", st, err)
	}
	if st, err := e.Resume(ctx, "w"); err != nil || st.State != StateWaiting {
		t.Fatalf("Resume = %+v, %v", st, err)
	}
	if c.get("charge") != 1 {
		t.Fatalf("charge ran %d times, want 1", c.get("charge"))
	}
}

func TestParallelStepsResumeWhereTheyStopped(t *testing.T) {
	store := NewMemoryJournal()
	c := newCalls()
	crash := true
	wf := func(cancel context.CancelFunc) Workflow {
		return func(ctx context.Context, x *Exec) (any, error) {
			third := val(c, "c", 3)
			if crash {
				third = crashAt(c, "c", cancel)
			}
			a := Go(ctx, x, "a", val(c, "a", 1))
			b := Go(ctx, x, "b", val(c, "b", 2))
			cc := Go(ctx, x, "c", third)
			if err := All(ctx, a, b, cc); err != nil {
				return nil, err
			}
			av, _ := a.Get(ctx)
			bv, _ := b.Get(ctx)
			cv, _ := cc.Get(ctx)
			return Step(ctx, x, "d", val(c, "d", av+bv+cv))
		}
	}
	ctx1, cancel := context.WithCancel(context.Background())
	first := New(store)
	first.Register("fan", "v1", wf(cancel))
	first.Start(ctx1, "w", "fan", nil)

	crash = false
	second := New(store)
	second.Register("fan", "v1", wf(nil))
	st, err := second.Resume(context.Background(), "w")
	if err != nil || st.State != StateDone || string(st.Output) != "6" {
		t.Fatalf("status = %+v, %v; want done with 6", st, err)
	}
	// a and b may or may not have finished before the crash in c cancelled
	// the run, so each ran once or twice. c ran twice, d once.
	for _, n := range []string{"a", "b"} {
		if got := c.get(n); got < 1 || got > 2 {
			t.Fatalf("%s ran %d times", n, got)
		}
	}
	if c.get("c") != 2 || c.get("d") != 1 {
		t.Fatalf("calls c=%d d=%d, want 2 1", c.get("c"), c.get("d"))
	}
}

func TestParallelStepsAreNotRerunAfterTheyRecord(t *testing.T) {
	ctx := context.Background()
	c := newCalls()
	e := New(NewMemoryJournal())
	e.Register("fan", "v1", func(ctx context.Context, x *Exec) (any, error) {
		fs := []Waiter{}
		for i := 0; i < 5; i++ {
			name := fmt.Sprintf("task-%d", i)
			fs = append(fs, Go(ctx, x, name, val(c, name, i)))
		}
		if err := All(ctx, fs...); err != nil {
			return nil, err
		}
		return Await[int](x, "go")
	})
	e.Start(ctx, "w", "fan", nil)
	e.Signal(ctx, "w", "go", 1)
	if st, err := e.Resume(ctx, "w"); err != nil || st.State != StateDone {
		t.Fatalf("Resume = %+v, %v", st, err)
	}
	for i := 0; i < 5; i++ {
		if n := c.get(fmt.Sprintf("task-%d", i)); n != 1 {
			t.Fatalf("task-%d ran %d times, want 1", i, n)
		}
	}
}

// Engine B resumes and finishes the workflow while engine A is inside a
// step. A's next write finds B's steps and stops with ErrConflict.
func TestASecondEngineTakesOver(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	b := New(store)
	a := New(store)
	b.Register("w", "v1", func(ctx context.Context, x *Exec) (any, error) {
		return Step(ctx, x, "s", val(newCalls(), "s", 2))
	})
	a.Register("w", "v1", func(ctx context.Context, x *Exec) (any, error) {
		return Step(ctx, x, "s", func(ctx context.Context) (int, error) {
			if _, err := b.Resume(ctx, x.ID()); err != nil {
				return 0, err
			}
			return 1, nil
		})
	})
	_, err := a.Start(ctx, "id", "w", nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("A's Start = %v, want ErrConflict", err)
	}
	st, _ := b.Resume(ctx, "id")
	if string(st.Output) != "2" {
		t.Fatalf("output = %s, want B's 2", st.Output)
	}
}

func TestKeyNamesTheStep(t *testing.T) {
	ctx := context.Background()
	e := New(NewMemoryJournal())
	var got string
	e.Register("w", "v1", func(ctx context.Context, x *Exec) (any, error) {
		return Step(ctx, x, "pay", func(ctx context.Context) (int, error) { got = Key(ctx); return 1, nil })
	})
	e.Start(ctx, "order-7", "w", nil)
	if got != "order-7/pay" || Key(ctx) != "" {
		t.Fatalf("Key in step = %q, outside = %q", got, Key(ctx))
	}
}
