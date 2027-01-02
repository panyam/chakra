package codefix

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/mcpkit/core"
)

// groupSlots limits the groups running at once, over every test here. Each
// runs go commands that start processes of their own.
var groupSlots = make(chan struct{}, 4)

// inGroups splits ts into four groups, each with every fourth task, and calls
// run on all four at once. One case is a dozen short go commands in a row, so
// one group at a time leaves most of the machine idle.
func inGroups(ts []task, run func(group []task)) {
	const n = 4
	groups := make([][]task, n)
	for i, task := range ts {
		groups[i%n] = append(groups[i%n], task)
	}
	var wg sync.WaitGroup
	for _, g := range groups {
		wg.Go(func() {
			groupSlots <- struct{}{}
			defer func() { <-groupSlots }()
			run(g)
		})
	}
	wg.Wait()
}

// climb runs the ladder's six steps over ts on the scripted model, and
// returns how many tasks each step fixed. Each group climbs a ladder of its
// own, since the cases of one ladder share a workspace.
func climb(t *testing.T, ts []task) (passed []int, tables string) {
	t.Helper()
	var mu sync.Mutex
	inGroups(ts, func(group []task) {
		l, stop, err := ladderOver(t.Name(), group)
		if err != nil {
			t.Error(err)
			return
		}
		defer stop()
		r := l.Run(context.Background(), eval.Suite{Config: agent.RunnerConfig{Provider: Scripted(), Instructions: Instructions, MaxSteps: 10}})
		mu.Lock()
		defer mu.Unlock()
		tables += r.Table()
		if passed == nil {
			passed = make([]int, len(r.Steps))
		}
		for i, s := range r.Steps {
			if s.Err != "" {
				t.Errorf("%s: %s", s.Step, s.Err)
			}
			passed[i] += s.Report.Passed
		}
	})
	return passed, tables
}

// Each step fixes more tasks on the scripted model, through the real file
// and exec tools in a copy of the module.
func TestEachStepFixesMore(t *testing.T) {
	t.Parallel()
	got, tables := climb(t, tasks)
	if want := []int{2, 4, 5, 6, 7, 8}; !slices.Equal(got, want) {
		t.Errorf("passed per step = %v, want %v\n%s", got, want, tables)
	}
}

// The hard tasks climb on the stand-in too, one habit per step (#455).
func TestTheHardTasksClimb(t *testing.T) {
	t.Parallel()
	got, tables := climb(t, hardTasks)
	if want := []int{3, 6, 8, 10, 13, 15}; !slices.Equal(got, want) {
		t.Errorf("passed per step = %v, want %v\n%s", got, want, tables)
	}
}

// Before a case sets up its copy, the tools still list, so a walk can say
// what a step offers, and a call is refused, so nothing edits the fixture.
func TestToolsListButRefuseCallsWithoutAWorkspace(t *testing.T) {
	t.Parallel()
	k := &kit{ws: &workspace{}, tests: true}
	defs, err := k.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "edit_file") || !slices.Contains(names, "run_tests") {
		t.Errorf("tools = %v, want edit_file and run_tests", names)
	}
	if _, err := k.Call(context.Background(), "read_file", map[string]any{"path": "go.mod"}); !errors.Is(err, errNoWorkspace) {
		t.Errorf("a call without a workspace = %v, want errNoWorkspace", err)
	}
}

// The repo map shows that cart's Priciest calls money.Max, which is what
// sends a model from the report package to the bug.
func TestRepoMapLinksPriciestToMax(t *testing.T) {
	t.Parallel()
	dir, err := tasks[3].workspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := repoMap(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m, "cart/cart.go: (*Cart).Total, (*Cart).Priciest, (*Cart).Counts; calls money.Sum, money.Max") {
		t.Errorf("repo map:\n%s", m)
	}
}

// On the vet step, an edit that changes money.Max's results comes back with
// go vet's report on the callers it broke in other files.
func TestVetOnEditReportsTheCallersAnEditBreaks(t *testing.T) {
	t.Parallel()
	dir, err := tasks[5].workspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := &workspace{dir: dir}
	k := &kit{ws: ws, tests: true, vet: true}
	call := func(name string, args map[string]any) string {
		t.Helper()
		// Through JSON, as a model's arguments arrive.
		raw, _ := json.Marshal(args)
		var bound map[string]any
		if err := json.Unmarshal(raw, &bound); err != nil {
			t.Fatal(err)
		}
		info := agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: name, Args: core.NewRawJSON(raw)}}
		res, err := ws.checkAfterWrite(context.Background(), info, func(ctx context.Context, info agent.ToolCallInfo) (*core.ToolResult, error) {
			return k.Call(ctx, name, bound)
		})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, c := range res.Content {
			b.WriteString(c.Text + "\n")
		}
		return b.String()
	}
	read := call("read_file", map[string]any{"path": "money/money.go"})
	if strings.Contains(read, "Check vet") {
		t.Errorf("a read ran the check:\n%s", read)
	}
	hash := ""
	for _, line := range strings.Split(read, "\n") {
		if h, ok := strings.CutPrefix(line, "hash: "); ok {
			hash = strings.Fields(h)[0]
		}
	}
	got := call("edit_file", map[string]any{"path": "money/money.go", "expect_hash": hash, "edits": []map[string]string{
		{"old": "func Max(xs []int) int {", "new": "func Max(xs []int) (int, bool) {"},
		{"old": "return best\n", "new": "return best, true\n"},
	}})
	if !strings.Contains(got, "Check vet (go vet ./...) fails after this edit") || !strings.Contains(got, "cart/cart.go") {
		t.Errorf("the edit's result doesn't name the broken caller:\n%s", got)
	}
}

// Two copies of the module share go's test cache, so a passing package one
// case ran comes back cached in the next.
func TestCopiesShareTheTestCache(t *testing.T) {
	t.Parallel()
	var out string
	for i := 0; i < 2; i++ {
		dir, err := tasks[0].workspace(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := tasks[0].fix(dir); err != nil {
			t.Fatal(err)
		}
		out, _ = runTests(dir, 1)
	}
	if !strings.Contains(out, "example.com/shopkit/cart\t(cached)") {
		t.Errorf("the second copy's cart package isn't cached:\n%s", out)
	}
}

// Codefix's cases share one workspace, so the exercise refuses to run them
// in parallel. A PAR=4 probe on the hard tasks graded each case against
// another's edits.
func TestCasesRunOneAtATime(t *testing.T) {
	a := Agent()
	if err := a.CheckPar(4); err == nil {
		t.Error("CheckPar(4) = nil, want an error")
	}
	if err := a.CheckPar(1); err != nil {
		t.Errorf("CheckPar(1) = %v, want nil", err)
	}
}
