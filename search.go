package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
)

// ErrSearchNodes says a Search stopped because it reached MaxNodes.
var ErrSearchNodes = errors.New("agent: search reached its node cap")

// SearchPolicy picks which state a Search expands next.
type SearchPolicy int

const (
	// SearchBeam expands a whole level at a time and keeps the Width
	// highest-scoring children as the next level.
	SearchBeam SearchPolicy = iota
	// SearchBestFirst always expands the highest-scoring open state, at any
	// depth. Ties go to the state created first.
	SearchBestFirst
	// SearchMCTS runs Monte Carlo tree search (#392). Each round walks down
	// from the root by UCT, expands the first node it reaches that hasn't
	// been expanded, plays a Rollout from that node's first new child, and
	// adds the rollout's value to every node on the path. A child no
	// rollout has visited goes first, so the search tries each branch once
	// before it deepens the ones whose rollouts scored well. A done node is
	// rolled out once, since it is already finished, and the walk skips a
	// branch once every node under it is done and rolled out. The search
	// ends early when the whole tree is.
	SearchMCTS
)

// Search runs a bounded search over states (#388). Imagine a word problem
// solved one line at a time. The model proposes a few next lines from the
// lines so far (Expand). A checker or the model scores each one, or throws
// it out (Verify). Code decides which partial solution to extend next
// (Policy), joins two that reached the same working (Key), and stops at a
// checked answer or when the budget runs out.
//
// The model runs Expand and Verify, and code runs the rest the same way
// every time. So it is test-time compute over model and checker calls,
// like Consensus, and not a workflow engine (A8). Callbacks run one at a
// time, in creation order, so deterministic callbacks with fixed seeds
// give the same tree on every run.
//
// A best-of-N rerank is the one-level case: Expand returns N candidates
// from the root, Verify scores each, and MaxDepth is 1.
type Search[S any] struct {
	// Expand proposes the states that follow n. seed is distinct for each
	// Expand and Rollout call in a run, counting from SeedBase. An Expand that draws
	// several children derives their seeds from it, such as seed*k+i. An
	// error other than the budget's or ctx's leaves n with no children,
	// and the search goes on.
	Expand func(ctx context.Context, n SearchNode[S], seed int) ([]S, error)

	// Verify judges child, a state Expand proposed from parent. Its Score
	// is the child's own, so a caller that scores whole paths combines it
	// with parent.Score itself. An error other than the budget's or ctx's
	// prunes the child.
	Verify func(ctx context.Context, parent SearchNode[S], child S) (Verdict, error)

	// Key gives a state's canonical form. A state whose key an earlier
	// state already has is dropped before Verify runs, so the tree becomes
	// a graph and equal states cost one check. ok=false leaves the state
	// out of merging. Nil merges nothing.
	Key func(S) (key string, ok bool)

	// Policy picks the next state to expand. The zero value is SearchBeam.
	Policy SearchPolicy

	// Rollout plays on from n to a finished state, such as a model writing
	// the rest of a solution, and scores it. MCTS needs it, and the other
	// policies ignore it. value should fall in [0, 1], so that Exploration
	// keeps its usual meaning. An error other than the budget's or ctx's
	// counts as a rollout of value 0 and records no finished state.
	Rollout func(ctx context.Context, n SearchNode[S], seed int) (finished S, value float64, err error)

	// MaxRollouts is how many rollouts MCTS plays. MCTS needs at least 1.
	MaxRollouts int

	// Exploration is MCTS's UCT constant. Higher values try less-visited
	// branches more often. Zero or below means √2.
	Exploration float64

	// Width is how many states each beam level keeps. Values below 1 mean
	// 1. Best-first ignores it.
	Width int

	// MaxDepth stops expanding states at this depth, where the root is 0.
	// Zero means no limit.
	MaxDepth int

	// MaxNodes caps the states Verify judges, across the run. Zero means
	// no cap. Reaching it stops the search with ErrSearchNodes.
	MaxNodes int

	// SeedBase is the first expansion's seed. A caller that searches the
	// same root more than once, such as an eval repeating a case, sets a
	// different base each time.
	SeedBase int

	// TreeBudget caps model calls and tokens across the whole search when
	// set, as it caps a Consensus vote. Expand and Verify charge it through
	// ctx. Reaching it stops the search with ErrTreeBudget.
	TreeBudget TreeBudget
}

// Verdict is Verify's judgement of one state.
type Verdict struct {
	// Prune throws the state out. It is neither expanded nor a goal.
	Prune bool
	// Score ranks the state. Higher is better.
	Score float64
	// Done marks a goal, such as a final answer that passed its check. A
	// done state is not expanded.
	Done bool
}

// SearchNode is one state the search kept.
type SearchNode[S any] struct {
	// ID is the node's place in SearchResult.Nodes. The root is 0.
	ID int
	// Parent is the parent's ID, -1 for the root.
	Parent int
	// Depth is the number of expansions from the root.
	Depth int
	// State is what Expand proposed.
	State S
	// Score is Verify's score. The root's is 0.
	Score float64
	// Done says Verify marked it a goal.
	Done bool
	// Visits counts the MCTS rollouts played from this node or below it,
	// and Value sums their values. Other policies leave both at zero.
	Visits int
	Value  float64
}

// SearchRollout is one MCTS rollout.
type SearchRollout[S any] struct {
	// From is the ID of the node the rollout started at.
	From int
	// State is the finished state Rollout returned.
	State S
	// Value is Rollout's score for it.
	Value float64
}

// SearchResult is what a Search found.
type SearchResult[S any] struct {
	// Goal is the done node the policy settled on, nil when none was found.
	// Beam takes the highest-scoring done node of the first level that has
	// one. Best-first takes the first done node it would expand next, so
	// open states that score higher go first. MCTS takes the done node with
	// the highest mean rollout value among those visited, the earliest on
	// ties.
	Goal *SearchNode[S]
	// Best is the highest-scoring node that wasn't pruned, done or not,
	// with ties to the earlier node. A caller with no Goal can fall back
	// to it. It is the root when nothing else survived.
	Best *SearchNode[S]
	// Nodes holds every kept node, by ID.
	Nodes []SearchNode[S]
	// Rollouts holds MCTS's finished states in the order played. A caller
	// can tally them, such as votes for an answer, rather than take Goal.
	Rollouts []SearchRollout[S]
	// Expanded counts Expand calls, Pruned the states Verify threw out,
	// and Merged the states Key dropped as equal to an earlier one.
	Expanded, Pruned, Merged int
	// Failed counts Expand and Verify calls that returned an error, and
	// FirstErr holds the first such error's text.
	Failed   int
	FirstErr string
	// Stopped is why the search ended early: ErrSearchNodes,
	// ErrTreeBudget, or ctx's error. Nil when it ran out of states to
	// expand, hit MaxDepth everywhere, or found a goal.
	Stopped error
}

// Path is the chain of states from the root to n, root first.
func (r *SearchResult[S]) Path(n *SearchNode[S]) []S {
	var out []S
	for id := n.ID; id >= 0; id = r.Nodes[id].Parent {
		out = append(out, r.Nodes[id].State)
	}
	slices.Reverse(out)
	return out
}

// Run searches from root. It returns an error only for a misconfigured
// Search. Everything else, including a stop, is on the result.
func (s *Search[S]) Run(ctx context.Context, root S) (*SearchResult[S], error) {
	if s.Expand == nil || s.Verify == nil {
		return nil, fmt.Errorf("agent: Search requires Expand and Verify")
	}
	if s.Policy == SearchMCTS && (s.Rollout == nil || s.MaxRollouts < 1) {
		return nil, fmt.Errorf("agent: an MCTS Search requires Rollout and MaxRollouts")
	}
	if !s.TreeBudget.zero() && treeBudgetFrom(ctx) == nil {
		ctx = WithTreeBudget(ctx, s.TreeBudget)
	}
	r := &searchRun[S]{s: s, out: &SearchResult[S]{}, seen: map[string]bool{}}
	r.add(SearchNode[S]{Parent: -1, State: root})
	if s.Key != nil {
		if k, ok := s.Key(root); ok {
			r.seen[k] = true
		}
	}
	switch s.Policy {
	case SearchBestFirst:
		r.bestFirst(ctx)
	case SearchMCTS:
		r.mcts(ctx)
	default:
		r.beam(ctx)
	}
	best := 0
	for i, n := range r.out.Nodes {
		if n.Score > r.out.Nodes[best].Score {
			best = i
		}
	}
	r.out.Best = &r.out.Nodes[best]
	if r.goal >= 0 {
		r.out.Goal = &r.out.Nodes[r.goal]
	}
	return r.out, nil
}

type searchRun[S any] struct {
	s    *Search[S]
	out  *SearchResult[S]
	seen map[string]bool
	goal int
	// calls counts Expand and Rollout calls, for their seeds.
	calls int
	// kids holds each expanded node's kept children, for MCTS.
	kids map[int][]int
	// spent marks MCTS nodes with nothing left to roll out: a done node
	// after its rollout, or an expanded node whose children are all spent.
	spent map[int]bool
}

func (r *searchRun[S]) add(n SearchNode[S]) int {
	n.ID = len(r.out.Nodes)
	r.out.Nodes = append(r.out.Nodes, n)
	if n.ID == 0 {
		r.goal = -1
	}
	return n.ID
}

// stop records a budget or ctx error and reports whether err was one.
func (r *searchRun[S]) stop(ctx context.Context, err error) bool {
	switch {
	case errors.Is(err, ErrTreeBudget):
		r.out.Stopped = ErrTreeBudget
	case ctx.Err() != nil:
		r.out.Stopped = ctx.Err()
	default:
		return false
	}
	return true
}

func (r *searchRun[S]) fail(err error) {
	r.out.Failed++
	if r.out.FirstErr == "" {
		r.out.FirstErr = err.Error()
	}
}

// expand runs Expand on node id and verifies each child in order. It
// returns the IDs of the children kept, and false when the search must
// stop.
func (r *searchRun[S]) expand(ctx context.Context, id int) ([]int, bool) {
	if err := ctx.Err(); err != nil {
		r.out.Stopped = err
		return nil, false
	}
	parent := r.out.Nodes[id]
	seed := r.s.SeedBase + r.calls
	r.calls++
	r.out.Expanded++
	states, err := r.s.Expand(ctx, parent, seed)
	if err != nil {
		if r.stop(ctx, err) {
			return nil, false
		}
		r.fail(err)
		return nil, true
	}
	var kept []int
	for _, st := range states {
		if r.s.Key != nil {
			if k, ok := r.s.Key(st); ok {
				if r.seen[k] {
					r.out.Merged++
					continue
				}
				r.seen[k] = true
			}
		}
		if r.s.MaxNodes > 0 && len(r.out.Nodes)-1+r.out.Pruned >= r.s.MaxNodes {
			r.out.Stopped = ErrSearchNodes
			return kept, false
		}
		v, err := r.s.Verify(ctx, parent, st)
		if err != nil {
			if r.stop(ctx, err) {
				return kept, false
			}
			r.fail(err)
			r.out.Pruned++
			continue
		}
		if v.Prune {
			r.out.Pruned++
			continue
		}
		kept = append(kept, r.add(SearchNode[S]{Parent: id, Depth: parent.Depth + 1, State: st, Score: v.Score, Done: v.Done}))
	}
	return kept, true
}

func (r *searchRun[S]) canExpand(id int) bool {
	n := r.out.Nodes[id]
	return !n.Done && (r.s.MaxDepth <= 0 || n.Depth < r.s.MaxDepth)
}

func (r *searchRun[S]) beam(ctx context.Context) {
	width := max(r.s.Width, 1)
	level := []int{0}
	for len(level) > 0 {
		var next []int
		for _, id := range level {
			if !r.canExpand(id) {
				continue
			}
			kids, ok := r.expand(ctx, id)
			next = append(next, kids...)
			if !ok {
				r.pickGoal(next)
				return
			}
		}
		if r.pickGoal(next) {
			return
		}
		slices.SortStableFunc(next, func(a, b int) int {
			return cmpScore(r.out.Nodes[a].Score, r.out.Nodes[b].Score)
		})
		level = next[:min(width, len(next))]
	}
}

// pickGoal sets the goal to the highest-scoring done node among ids, the
// earliest on ties, and reports whether there was one.
func (r *searchRun[S]) pickGoal(ids []int) bool {
	for _, id := range ids {
		n := r.out.Nodes[id]
		if n.Done && (r.goal < 0 || n.Score > r.out.Nodes[r.goal].Score) {
			r.goal = id
		}
	}
	return r.goal >= 0
}

func (r *searchRun[S]) bestFirst(ctx context.Context) {
	open := []int{0}
	for len(open) > 0 {
		// open is kept sorted, best first, earliest first on ties. A done
		// node waits its turn like any other, so a better partial state
		// is expanded before a poorly scored answer is accepted.
		id := open[0]
		open = open[1:]
		if r.out.Nodes[id].Done {
			r.goal = id
			return
		}
		if !r.canExpand(id) {
			continue
		}
		kids, ok := r.expand(ctx, id)
		if !ok {
			r.pickGoal(kids)
			return
		}
		open = append(open, kids...)
		slices.SortStableFunc(open, func(a, b int) int {
			if c := cmpScore(r.out.Nodes[a].Score, r.out.Nodes[b].Score); c != 0 {
				return c
			}
			return a - b
		})
	}
}

// cmpScore orders higher scores first.
func cmpScore(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

func (r *searchRun[S]) mcts(ctx context.Context) {
	c := r.s.Exploration
	if c <= 0 {
		c = math.Sqrt2
	}
	r.kids, r.spent = map[int][]int{}, map[int]bool{}
	for played := 0; played < r.s.MaxRollouts && !r.spent[0]; played++ {
		if err := ctx.Err(); err != nil {
			r.out.Stopped = err
			break
		}
		id := 0
		for kids, ok := r.kids[id]; ok && len(kids) > 0; kids, ok = r.kids[id] {
			id = r.uct(kids, r.out.Nodes[id].Visits, c)
		}
		if _, expanded := r.kids[id]; !expanded && r.canExpand(id) {
			kids, ok := r.expand(ctx, id)
			r.kids[id] = kids
			if !ok {
				break
			}
			if len(kids) > 0 {
				id = kids[0]
			}
		}
		seed := r.s.SeedBase + r.calls
		r.calls++
		st, v, err := r.s.Rollout(ctx, r.out.Nodes[id], seed)
		if err != nil {
			if r.stop(ctx, err) {
				break
			}
			r.fail(err)
			v = 0
		} else {
			r.out.Rollouts = append(r.out.Rollouts, SearchRollout[S]{From: id, State: st, Value: v})
		}
		r.spent[id] = r.out.Nodes[id].Done
		for n := id; n >= 0; n = r.out.Nodes[n].Parent {
			r.out.Nodes[n].Visits++
			r.out.Nodes[n].Value += v
			if kids := r.kids[n]; len(kids) > 0 && !slices.ContainsFunc(kids, func(k int) bool { return !r.spent[k] }) {
				r.spent[n] = true
			}
		}
	}
	for i, n := range r.out.Nodes {
		if n.Done && n.Visits > 0 && (r.goal < 0 || mean(n) > mean(r.out.Nodes[r.goal])) {
			r.goal = i
		}
	}
}

// uct picks the child to walk into, among those not spent: the first one
// no rollout has visited, or else the one with the highest mean value plus
// c times the exploration term, the earliest on ties.
func (r *searchRun[S]) uct(kids []int, parentVisits int, c float64) int {
	best, bestScore := -1, math.Inf(-1)
	for _, k := range kids {
		n := r.out.Nodes[k]
		if r.spent[k] {
			continue
		}
		if n.Visits == 0 {
			return k
		}
		score := mean(n) + c*math.Sqrt(math.Log(float64(parentVisits))/float64(n.Visits))
		if score > bestScore {
			best, bestScore = k, score
		}
	}
	return best
}

func mean[S any](n SearchNode[S]) float64 {
	if n.Visits == 0 {
		return 0
	}
	return n.Value / float64(n.Visits)
}
