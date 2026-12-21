package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

var (
	// ErrUnknownKind means a node names a kind the engine has not registered.
	ErrUnknownKind = errors.New("durable: node kind not registered")
	// ErrBadGraph means a node set has a cycle, a repeated ID, or an After
	// edge to a node that does not exist.
	ErrBadGraph = errors.New("durable: bad graph")
)

// Node is one task in a graph, as data. A model's plan, a config file or a
// UI can build nodes, and the journal can store them. Kind names a function
// registered with RegisterKind, and Input is its argument as JSON. A node runs
// once every node in After has finished.
type Node struct {
	ID    string          `json:"id"`
	After []string        `json:"after,omitempty"`
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input,omitempty"`
}

// NodeInput is what a kind's function gets: its node, and the output of each
// node in its After list, by ID.
type NodeInput struct {
	Node Node
	Deps map[string]json.RawMessage
}

// Result is what a kind's function returns. Value becomes the node's output.
// Add puts more nodes into the running graph. They are recorded with the
// node's output, so a resume grows the same graph. An added node's After may
// name a starting node, the node that added it, that node's ancestors, or a
// node added with it. A resume finishes recorded nodes in any order, and
// those are the nodes that exist in every order.
type Result struct {
	Value any
	Add   []Node
}

// KindFunc runs one node. It runs as a step, so it runs at least once and its
// result is recorded; see Key.
type KindFunc func(ctx context.Context, in NodeInput) (Result, error)

// RegisterKind adds a node kind under name. A resuming program registers the
// same kinds, since the journal holds kind names and never code.
func (e *Engine) RegisterKind(name string, fn KindFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.kinds == nil {
		e.kinds = map[string]KindFunc{}
	}
	e.kinds[name] = fn
}

func (e *Engine) kind(name string) (KindFunc, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	fn, ok := e.kinds[name]
	return fn, ok
}

// GraphOption configures RunGraph.
type GraphOption func(*graphConfig)

type graphConfig struct{ parallel int }

// Parallel caps how many nodes run at once. Zero, the default, means no cap.
func Parallel(n int) GraphOption { return func(c *graphConfig) { c.parallel = n } }

// recorded is a node's journal value: its output and the nodes it added.
type recorded struct {
	Value json.RawMessage `json:"value,omitempty"`
	Add   []Node          `json:"add,omitempty"`
}

func nodeStep(id string) string { return "node:" + id }

// RunGraph runs nodes, each as a step named "node:<ID>". A node starts once
// every node in its After list has finished, so independent nodes run in
// parallel. A node can add more nodes through Result.Add, and the graph is
// done when no node is left. It returns each node's output by ID.
//
// The first failure stops new nodes from starting. RunGraph waits for the
// running ones, then returns that failure. On a resume, finished nodes return
// their recorded outputs and additions, so the graph grows the same way
// without running them.
//
// The node set must have no cycles, no repeated IDs, and no After edge
// outside the rules on Result.Add, and every kind must be registered. RunGraph checks the
// starting nodes and each batch of added nodes, and fails with ErrBadGraph or
// ErrUnknownKind before running them.
func RunGraph(ctx context.Context, x *Exec, nodes []Node, opts ...GraphOption) (map[string]json.RawMessage, error) {
	var cfg graphConfig
	for _, o := range opts {
		o(&cfg)
	}
	g := &graph{x: x, nodes: map[string]Node{}, out: map[string]json.RawMessage{}, started: map[string]bool{}, initial: map[string]bool{}}
	if err := g.add(nodes, ""); err != nil {
		return nil, err
	}

	type done struct {
		id  string
		rec recorded
		err error
	}
	finished := make(chan done)
	running := 0
	var first error
	for {
		if first == nil {
			for _, n := range g.ready() {
				if cfg.parallel > 0 && running >= cfg.parallel {
					break
				}
				g.started[n.ID] = true
				running++
				in := NodeInput{Node: n, Deps: g.deps(n)}
				go func() {
					rec, err := Step(ctx, x, nodeStep(n.ID), func(ctx context.Context) (recorded, error) {
						return g.runNode(ctx, in)
					})
					finished <- done{n.ID, rec, err}
				}()
			}
		}
		if running == 0 {
			break
		}
		d := <-finished
		running--
		if d.err != nil {
			if first == nil {
				first = d.err
			}
			continue
		}
		g.out[d.id] = d.rec.Value
		if err := g.add(d.rec.Add, d.id); err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return nil, first
	}
	return g.out, nil
}

type graph struct {
	x       *Exec
	nodes   map[string]Node
	out     map[string]json.RawMessage
	started map[string]bool
	initial map[string]bool // the starting nodes
}

func (g *graph) runNode(ctx context.Context, in NodeInput) (recorded, error) {
	fn, ok := g.x.engine.kind(in.Node.Kind)
	if !ok {
		return recorded{}, fmt.Errorf("%w: %q", ErrUnknownKind, in.Node.Kind)
	}
	res, err := fn(ctx, in)
	if err != nil {
		return recorded{}, err
	}
	raw, err := json.Marshal(res.Value)
	if err != nil {
		return recorded{}, fmt.Errorf("node %q output: %w", in.Node.ID, err)
	}
	return recorded{Value: raw, Add: res.Add}, nil
}

// add checks a batch of nodes and adds them to the graph. parent is the node
// that added the batch, or "" for the starting nodes. Edges into the batch
// come only from the batch, so a cycle can only lie inside it.
func (g *graph) add(batch []Node, parent string) error {
	ids := map[string]bool{}
	for _, n := range batch {
		switch {
		case n.ID == "":
			return fmt.Errorf("%w: a node has no ID", ErrBadGraph)
		case ids[n.ID] || g.has(n.ID):
			return fmt.Errorf("%w: node %q appears twice", ErrBadGraph, n.ID)
		}
		if _, ok := g.x.engine.kind(n.Kind); !ok {
			return fmt.Errorf("%w: %q, on node %q", ErrUnknownKind, n.Kind, n.ID)
		}
		ids[n.ID] = true
	}
	reach := g.lineage(parent)
	for _, n := range batch {
		for _, a := range n.After {
			if !ids[a] && !reach[a] && !g.initial[a] {
				return fmt.Errorf("%w: node %q runs after %q, which is not a starting node, the node that added it, one of its ancestors, or in its batch", ErrBadGraph, n.ID, a)
			}
		}
	}
	if cyc := cycle(batch, ids); cyc != "" {
		return fmt.Errorf("%w: node %q is in a cycle", ErrBadGraph, cyc)
	}
	for _, n := range batch {
		g.nodes[n.ID] = n
		if parent == "" {
			g.initial[n.ID] = true
		}
	}
	return nil
}

// lineage returns id and every node it runs after, directly or not.
func (g *graph) lineage(id string) map[string]bool {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		for _, a := range g.nodes[id].After {
			walk(a)
		}
	}
	walk(id)
	return seen
}

func (g *graph) has(id string) bool { _, ok := g.nodes[id]; return ok }

// ready returns the nodes not yet started whose After nodes have all
// finished, sorted by ID so a run starts them in the same order each time.
func (g *graph) ready() []Node {
	var out []Node
	for id, n := range g.nodes {
		if g.started[id] {
			continue
		}
		ok := true
		for _, a := range n.After {
			if _, done := g.out[a]; !done {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (g *graph) deps(n Node) map[string]json.RawMessage {
	d := make(map[string]json.RawMessage, len(n.After))
	for _, a := range n.After {
		d[a] = g.out[a]
	}
	return d
}

// cycle returns the ID of a node on a cycle among batch's edges inside the
// batch, or "" if there is none.
func cycle(batch []Node, inBatch map[string]bool) string {
	edges := map[string][]string{}
	for _, n := range batch {
		for _, a := range n.After {
			if inBatch[a] {
				edges[n.ID] = append(edges[n.ID], a)
			}
		}
	}
	const (
		unseen = iota
		open
		closed
	)
	state := map[string]int{}
	var visit func(string) string
	visit = func(id string) string {
		switch state[id] {
		case open:
			return id
		case closed:
			return ""
		}
		state[id] = open
		for _, a := range edges[id] {
			if c := visit(a); c != "" {
				return c
			}
		}
		state[id] = closed
		return ""
	}
	for _, n := range batch {
		if c := visit(n.ID); c != "" {
			return c
		}
	}
	return ""
}
