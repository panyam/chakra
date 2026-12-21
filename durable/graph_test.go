package durable

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// graphFlow runs the nodes in its input as a graph and returns the outputs.
func graphFlow(opts ...GraphOption) Workflow {
	return func(ctx context.Context, x *Exec) (any, error) {
		var nodes []Node
		if err := x.Input(&nodes); err != nil {
			return nil, err
		}
		return RunGraph(ctx, x, nodes, opts...)
	}
}

func node(id, kind string, after ...string) Node { return Node{ID: id, Kind: kind, After: after} }

// echo returns its node's ID, after counting the call.
func echo(c *calls) KindFunc {
	return func(_ context.Context, in NodeInput) (Result, error) {
		c.hit(in.Node.ID)
		return Result{Value: in.Node.ID}, nil
	}
}

func outputs(t *testing.T, st Status) map[string]string {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(st.Output, &raw); err != nil {
		t.Fatalf("output %s: %v", st.Output, err)
	}
	out := map[string]string{}
	for k, v := range raw {
		var s string
		json.Unmarshal(v, &s)
		out[k] = s
	}
	return out
}

// Three nodes start together, and four more start once all three finish.
// The three wait for each other inside their kind, so the test only passes
// if they really run at the same time.
func TestGraphRunsIndependentNodesInParallel(t *testing.T) {
	ctx := context.Background()
	c := newCalls()
	var started sync.WaitGroup
	started.Add(3)
	var seen sync.Map
	e := New(NewMemoryJournal())
	e.RegisterKind("fetch", func(_ context.Context, in NodeInput) (Result, error) {
		started.Done()
		wait := make(chan struct{})
		go func() { started.Wait(); close(wait) }()
		select {
		case <-wait:
		case <-time.After(5 * time.Second):
			return Result{}, errors.New("the other fetches never started")
		}
		c.hit(in.Node.ID)
		return Result{Value: in.Node.ID}, nil
	})
	e.RegisterKind("use", func(_ context.Context, in NodeInput) (Result, error) {
		seen.Store(in.Node.ID, len(in.Deps))
		c.hit(in.Node.ID)
		return Result{Value: in.Node.ID}, nil
	})
	e.Register("g", "v1", graphFlow())
	nodes := []Node{
		node("a", "fetch"), node("b", "fetch"), node("c", "fetch"),
		node("d", "use", "a", "b", "c"), node("e", "use", "a", "b", "c"),
		node("f", "use", "a", "b", "c"), node("g", "use", "a", "b", "c"),
	}
	st, err := e.Start(ctx, "w", "g", nodes)
	if err != nil || st.State != StateDone {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if got := outputs(t, st); len(got) != 7 || got["d"] != "d" {
		t.Fatalf("outputs = %v", got)
	}
	for _, id := range []string{"d", "e", "f", "g"} {
		if n, _ := seen.Load(id); n != 3 {
			t.Fatalf("node %s saw %v deps, want 3", id, n)
		}
	}
}

func TestGraphParallelCapsRunningNodes(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	running, most := 0, 0
	e := New(NewMemoryJournal())
	e.RegisterKind("slow", func(_ context.Context, in NodeInput) (Result, error) {
		mu.Lock()
		running++
		if running > most {
			most = running
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return Result{Value: in.Node.ID}, nil
	})
	e.Register("g", "v1", graphFlow(Parallel(2)))
	var nodes []Node
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		nodes = append(nodes, node(id, "slow"))
	}
	if st, err := e.Start(ctx, "w", "g", nodes); err != nil || st.State != StateDone {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if most != 2 {
		t.Fatalf("at most %d nodes ran at once, want 2", most)
	}
}

func TestGraphRefusesBadStartingNodes(t *testing.T) {
	cases := map[string]struct {
		nodes []Node
		want  error
	}{
		"cycle":        {[]Node{node("a", "echo", "b"), node("b", "echo", "a")}, ErrBadGraph},
		"missing edge": {[]Node{node("a", "echo", "nope")}, ErrBadGraph},
		"repeated id":  {[]Node{node("a", "echo"), node("a", "echo")}, ErrBadGraph},
		"unknown kind": {[]Node{node("a", "teleport")}, ErrUnknownKind},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCalls()
			e := New(NewMemoryJournal())
			e.RegisterKind("echo", echo(c))
			e.Register("g", "v1", graphFlow())
			st, err := e.Start(context.Background(), "w", "g", tc.nodes)
			if tc.want == ErrUnknownKind {
				if !errors.Is(err, ErrUnknownKind) {
					t.Fatalf("Start = %+v, %v; want ErrUnknownKind", st, err)
				}
			} else if err != nil || st.State != StateFailed {
				t.Fatalf("status = %+v, %v; want failed", st, err)
			}
			if c.get("a") != 0 {
				t.Fatal("a node ran in a graph that should have been refused")
			}
		})
	}
}

// A planner node adds two fixes, the second after the first. The process
// dies in the second fix. The resume grows the same graph from the journal,
// and only the second fix runs again.
func TestGraphAdditionsSurviveARestart(t *testing.T) {
	store := NewMemoryJournal()
	c := newCalls()
	crash := true
	engine := func(cancel context.CancelFunc) *Engine {
		e := New(store)
		e.RegisterKind("plan", func(_ context.Context, in NodeInput) (Result, error) {
			c.hit(in.Node.ID)
			return Result{Value: "planned", Add: []Node{
				{ID: "fix/1", Kind: "fix", After: []string{"plan"}},
				{ID: "fix/2", Kind: "fix", After: []string{"fix/1"}},
			}}, nil
		})
		e.RegisterKind("fix", func(ctx context.Context, in NodeInput) (Result, error) {
			c.hit(in.Node.ID)
			if in.Node.ID == "fix/2" && crash {
				cancel()
				return Result{}, ctx.Err()
			}
			return Result{Value: in.Node.ID}, nil
		})
		e.Register("g", "v1", graphFlow())
		return e
	}
	ctx1, cancel := context.WithCancel(context.Background())
	if _, err := engine(cancel).Start(ctx1, "w", "g", []Node{node("plan", "plan")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("first run = %v, want context.Canceled", err)
	}

	crash = false
	st, err := engine(nil).Resume(context.Background(), "w")
	if err != nil || st.State != StateDone {
		t.Fatalf("resume = %+v, %v", st, err)
	}
	if got := outputs(t, st); got["plan"] != "planned" || got["fix/1"] != "fix/1" || got["fix/2"] != "fix/2" {
		t.Fatalf("outputs = %v", got)
	}
	if c.get("plan") != 1 || c.get("fix/1") != 1 || c.get("fix/2") != 2 {
		t.Fatalf("calls plan=%d fix/1=%d fix/2=%d, want 1 1 2", c.get("plan"), c.get("fix/1"), c.get("fix/2"))
	}
}

func TestGraphRefusesBadAdditions(t *testing.T) {
	cases := map[string][]Node{
		// The node a plan adds may not depend on a node that doesn't exist.
		"missing": {{ID: "x", Kind: "echo", After: []string{"nope"}}},
		// Nor on a node another branch added, since a replay may finish the
		// branches in either order.
		"other branch": {{ID: "x", Kind: "echo", After: []string{"side/1"}}},
		"cycle":        {{ID: "x", Kind: "echo", After: []string{"y"}}, {ID: "y", Kind: "echo", After: []string{"x"}}},
	}
	for name, add := range cases {
		t.Run(name, func(t *testing.T) {
			c := newCalls()
			e := New(NewMemoryJournal())
			e.RegisterKind("echo", echo(c))
			e.RegisterKind("side", func(_ context.Context, in NodeInput) (Result, error) {
				return Result{Value: 1, Add: []Node{{ID: "side/1", Kind: "echo"}}}, nil
			})
			e.RegisterKind("plan", func(_ context.Context, in NodeInput) (Result, error) {
				return Result{Value: 1, Add: add}, nil
			})
			e.Register("g", "v1", graphFlow())
			nodes := []Node{node("side", "side"), node("plan", "plan", "side")}
			st, err := e.Start(context.Background(), "w", "g", nodes)
			if err != nil || st.State != StateFailed {
				t.Fatalf("status = %+v, %v; want failed", st, err)
			}
			if c.get("x") != 0 {
				t.Fatal("a refused node ran")
			}
		})
	}
}

func TestGraphResumeWithoutTheKindFails(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryJournal()
	first := New(store)
	first.RegisterKind("echo", echo(newCalls()))
	first.Register("g", "v1", func(ctx context.Context, x *Exec) (any, error) {
		if _, err := RunGraph(ctx, x, []Node{node("a", "echo")}); err != nil {
			return nil, err
		}
		return Await[int](x, "go")
	})
	first.Start(ctx, "w", "g", nil)
	first.Signal(ctx, "w", "go", 1)

	second := New(store)
	second.Register("g", "v1", func(ctx context.Context, x *Exec) (any, error) {
		return RunGraph(ctx, x, []Node{node("a", "echo")})
	})
	if _, err := second.Resume(ctx, "w"); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("Resume without the echo kind = %v, want ErrUnknownKind", err)
	}
	// Nothing was recorded, so the fixed program resumes it.
	second.RegisterKind("echo", echo(newCalls()))
	st, err := second.Resume(ctx, "w")
	if err != nil || st.State != StateDone {
		t.Fatalf("Resume with the kind = %+v, %v", st, err)
	}
}
