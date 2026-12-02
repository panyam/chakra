package agent

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// Each state is a number. Expanding n proposes n*10+1, n*10+2 and n*10+3,
// and a state scores its last digit, so 3 beats 2 beats 1. A state of
// three digits is done.
func digits() *Search[int] {
	return &Search[int]{
		Expand: func(_ context.Context, n SearchNode[int], _ int) ([]int, error) {
			return []int{n.State*10 + 1, n.State*10 + 2, n.State*10 + 3}, nil
		},
		Verify: func(_ context.Context, _ SearchNode[int], c int) (Verdict, error) {
			return Verdict{Score: float64(c % 10), Done: c >= 100}, nil
		},
	}
}

func run(t *testing.T, s *Search[int]) *SearchResult[int] {
	t.Helper()
	r, err := s.Run(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func states(r *SearchResult[int]) []int {
	var out []int
	for _, n := range r.Nodes {
		out = append(out, n.State)
	}
	return out
}

func TestBeamKeepsTheWidthBestOfEachLevel(t *testing.T) {
	s := digits()
	s.Width = 2
	r := run(t, s)
	// Level 1 keeps 3 and 2. Level 2 expands 3 first, then 2, and keeps 33
	// and 23. Level 3 holds the goals, and 333 scores highest.
	want := []int{0, 1, 2, 3, 31, 32, 33, 21, 22, 23, 331, 332, 333, 231, 232, 233}
	if got := states(r); !slices.Equal(got, want) {
		t.Fatalf("nodes = %v, want %v", got, want)
	}
	if r.Goal == nil || r.Goal.State != 333 {
		t.Fatalf("goal = %+v, want 333", r.Goal)
	}
	if got := r.Path(r.Goal); !slices.Equal(got, []int{0, 3, 33, 333}) {
		t.Errorf("path = %v", got)
	}
	if r.Expanded != 5 || r.Stopped != nil {
		t.Errorf("expanded %d, stopped %v; want 5, nil", r.Expanded, r.Stopped)
	}
}

// A done state waits in the queue by its score. Expanding 1 creates the
// answer 13 before the answer 11, but 11 scores higher, so it wins.
func TestBestFirstAcceptsAnAnswerOnlyWhenItIsTheBestOpenState(t *testing.T) {
	s := digits()
	s.Policy = SearchBestFirst
	s.Expand = func(_ context.Context, n SearchNode[int], _ int) ([]int, error) {
		return []int{n.State*10 + 3, n.State*10 + 1}, nil
	}
	s.Verify = func(_ context.Context, _ SearchNode[int], c int) (Verdict, error) {
		score := map[int]float64{1: 2, 3: 1, 11: 3, 13: 1, 31: 0, 33: 0}
		return Verdict{Score: score[c], Done: c == 13 || c == 11}, nil
	}
	r := run(t, s)
	if r.Goal == nil || r.Goal.State != 11 {
		t.Fatalf("goal = %+v, want 11", r.Goal)
	}
}

func TestBestFirstExpandsTheHighestScoreAtAnyDepth(t *testing.T) {
	s := digits()
	s.Policy = SearchBestFirst
	// 2 scores above everything under 1, so after 3's line runs out of
	// better options it goes back up to 2 rather than down under 31.
	s.Verify = func(_ context.Context, _ SearchNode[int], c int) (Verdict, error) {
		score := map[int]float64{1: 1, 2: 5, 3: 9, 31: 4, 32: 3, 33: 2, 21: 8}
		return Verdict{Score: score[c], Done: c == 21}, nil
	}
	var order []int
	expand := s.Expand
	s.Expand = func(ctx context.Context, n SearchNode[int], seed int) ([]int, error) {
		order = append(order, n.State)
		return expand(ctx, n, seed)
	}
	r := run(t, s)
	if !slices.Equal(order, []int{0, 3, 2}) {
		t.Fatalf("expanded %v, want 0, 3, then 2", order)
	}
	if r.Goal == nil || r.Goal.State != 21 {
		t.Fatalf("goal = %+v, want 21", r.Goal)
	}
}

func TestKeyMergesEqualStates(t *testing.T) {
	s := digits()
	s.Width = 3
	s.MaxDepth = 2
	// States with the same digit sum are equal: 12 and 21 merge, and so on.
	s.Key = func(n int) (string, bool) {
		sum := 0
		for ; n > 0; n /= 10 {
			sum += n % 10
		}
		return strconv.Itoa(sum), true
	}
	var verified []int
	verify := s.Verify
	s.Verify = func(ctx context.Context, p SearchNode[int], c int) (Verdict, error) {
		verified = append(verified, c)
		return verify(ctx, p, c)
	}
	r := run(t, s)
	// Level 1 holds sums 1, 2, 3. Level 2 adds sums 4, 5, 6 once each, from
	// 3's children first: 31, 32, 33. Everything else repeats a sum.
	if want := []int{1, 2, 3, 31, 32, 33}; !slices.Equal(verified, want) {
		t.Fatalf("verified %v, want %v", verified, want)
	}
	if r.Merged != 6 {
		t.Errorf("merged %d, want 6", r.Merged)
	}
}

func TestAPrunedStateIsNeitherKeptNorExpanded(t *testing.T) {
	s := digits()
	s.Width = 3
	verify := s.Verify
	s.Verify = func(ctx context.Context, p SearchNode[int], c int) (Verdict, error) {
		if c%10 == 3 {
			return Verdict{Prune: true}, nil
		}
		return verify(ctx, p, c)
	}
	r := run(t, s)
	for _, n := range r.Nodes {
		if n.State%10 == 3 {
			t.Fatalf("pruned state %d was kept", n.State)
		}
	}
	if r.Goal == nil || r.Goal.State != 222 {
		t.Errorf("goal = %+v, want 222, the best with no 3", r.Goal)
	}
}

func TestMaxNodesStopsTheSearch(t *testing.T) {
	s := digits()
	s.Width = 3
	s.MaxNodes = 4
	r := run(t, s)
	if !errors.Is(r.Stopped, ErrSearchNodes) || len(r.Nodes) != 5 {
		t.Fatalf("stopped %v with %d nodes, want ErrSearchNodes and root + 4", r.Stopped, len(r.Nodes))
	}
	if r.Goal != nil || r.Best.State != 3 {
		t.Errorf("goal %+v best %+v; want no goal and best 3", r.Goal, r.Best)
	}
}

func TestATreeBudgetErrorStopsTheSearch(t *testing.T) {
	s := digits()
	expand := s.Expand
	s.Expand = func(ctx context.Context, n SearchNode[int], seed int) ([]int, error) {
		if n.Depth == 1 {
			return nil, ErrTreeBudget
		}
		return expand(ctx, n, seed)
	}
	r := run(t, s)
	if !errors.Is(r.Stopped, ErrTreeBudget) || r.Expanded != 2 {
		t.Fatalf("stopped %v after %d expansions, want ErrTreeBudget after 2", r.Stopped, r.Expanded)
	}
}

func TestAnExpandErrorLeavesTheNodeChildless(t *testing.T) {
	s := digits()
	s.Width = 2
	expand := s.Expand
	s.Expand = func(ctx context.Context, n SearchNode[int], seed int) ([]int, error) {
		if n.State == 3 {
			return nil, errors.New("server said no")
		}
		return expand(ctx, n, seed)
	}
	r := run(t, s)
	if r.Failed != 1 || r.FirstErr != "server said no" || r.Stopped != nil {
		t.Fatalf("failed %d %q stopped %v", r.Failed, r.FirstErr, r.Stopped)
	}
	if r.Goal == nil || r.Goal.State != 233 {
		t.Errorf("goal = %+v, want 233 from 2's line", r.Goal)
	}
}

func TestEachExpansionGetsItsOwnSeedFromSeedBase(t *testing.T) {
	s := digits()
	s.Width = 1
	s.SeedBase = 10
	var seeds []int
	expand := s.Expand
	s.Expand = func(ctx context.Context, n SearchNode[int], seed int) ([]int, error) {
		seeds = append(seeds, seed)
		return expand(ctx, n, seed)
	}
	run(t, s)
	if !slices.Equal(seeds, []int{10, 11, 12}) {
		t.Fatalf("seeds = %v, want 10, 11, 12", seeds)
	}
}

func TestASearchRepeatsItsTree(t *testing.T) {
	a, b := run(t, digits()), run(t, digits())
	if !reflect.DeepEqual(a.Nodes, b.Nodes) {
		t.Fatal("two runs built different trees")
	}
}

// Best-of-N is a search one level deep: N candidates, each scored, and the
// best one kept.
func TestBestOfNIsASearchOneLevelDeep(t *testing.T) {
	s := &Search[string]{
		MaxDepth: 1,
		Width:    5,
		Expand: func(context.Context, SearchNode[string], int) ([]string, error) {
			return []string{"4", "five", "5", "6"}, nil
		},
		Verify: func(_ context.Context, _ SearchNode[string], c string) (Verdict, error) {
			n, err := strconv.Atoi(c)
			if err != nil {
				return Verdict{Prune: true}, nil
			}
			return Verdict{Score: -float64((n - 5) * (n - 5)), Done: true}, nil
		},
	}
	r, err := s.Run(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Goal == nil || r.Goal.State != "5" || r.Pruned != 1 {
		t.Fatalf("goal %+v pruned %d; want 5 and 1", r.Goal, r.Pruned)
	}
}

func TestSearchNeedsExpandAndVerify(t *testing.T) {
	if _, err := (&Search[int]{}).Run(context.Background(), 0); err == nil {
		t.Fatal("a Search with no Expand or Verify should be refused")
	}
}
