package analyst

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

func testDB(t *testing.T) *database {
	t.Helper()
	d, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	return d
}

// Every gold query returns rows, and a one-value answer is what the
// case's report must state.
func TestEveryGoldQueryAnswers(t *testing.T) {
	d := testDB(t)
	for _, q := range questions {
		r, err := d.query(context.Background(), q.gold)
		if err != nil {
			t.Errorf("%q: %v", q.text, err)
			continue
		}
		if r.empty() {
			t.Errorf("%q: the gold query returns nothing", q.text)
			continue
		}
		if len(r.vals) == 1 && len(r.cols) == 1 {
			if _, ok := number(r.vals[0][0]); ok && !states(cell(r.vals[0][0]), q.says[0]) {
				t.Errorf("%q: gold is %v, but the report must say %q", q.text, r.vals[0][0], q.says[0])
			}
		}
	}
}

func rowsOf(cols []string, vals ...[]any) *rows { return &rows{cols: cols, vals: vals} }

func TestMatchesComparesRowsInAnyOrder(t *testing.T) {
	want := rowsOf([]string{"name"}, []any{"Nelson Square"}, []any{"Kings Cross"})
	for _, c := range []struct {
		name string
		got  *rows
		ok   bool
	}{
		{"same rows reordered", rowsOf([]string{"n"}, []any{"Kings Cross"}, []any{"Nelson Square"}), true},
		{"an extra column", rowsOf([]string{"c", "n"}, []any{int64(123), "Kings Cross"}, []any{int64(129), "Nelson Square"}), true},
		{"an extra row", rowsOf([]string{"n"}, []any{"Kings Cross"}, []any{"Nelson Square"}, []any{"Baker Lane"}), false},
		{"a wrong value", rowsOf([]string{"n"}, []any{"Kings Cross"}, []any{"Baker Lane"}), false},
		{"no rows", rowsOf([]string{"n"}), false},
	} {
		if got := matches(c.got, want); got != c.ok {
			t.Errorf("%s: matches = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestMatchesNumbersToTwoPlaces(t *testing.T) {
	want := rowsOf([]string{"p"}, []any{29.39})
	for _, c := range []struct {
		got any
		ok  bool
	}{
		{29.39, true}, {29.4, true}, {"29.39", true}, {0.2939, false}, {int64(29), false},
	} {
		if got := matches(rowsOf([]string{"x"}, []any{c.got}), want); got != c.ok {
			t.Errorf("%v against 29.39: matches = %v, want %v", c.got, got, c.ok)
		}
	}
	if !matches(rowsOf([]string{"x"}, []any{528.0}), rowsOf([]string{"c"}, []any{int64(528)})) {
		t.Error("528.0 should match 528")
	}
}

func TestRunSQLRunsOnlyOneRead(t *testing.T) {
	d := testDB(t)
	for _, q := range []string{
		"DELETE FROM trips",
		"DROP TABLE trips",
		"ATTACH DATABASE '/tmp/x.db' AS x",
		"SELECT 1; DELETE FROM trips",
		"WITH x AS (SELECT 1) DELETE FROM trips",
	} {
		if _, err := d.query(context.Background(), q); err == nil {
			t.Errorf("%q ran, want an error", q)
		}
	}
	r, err := d.query(context.Background(), "SELECT COUNT(*) FROM trips;")
	if err != nil || r.vals[0][0] != int64(2461) {
		t.Errorf("count = %v, %v; want 2461", r, err)
	}
}

func TestRunSQLShowsAtMostFiftyRows(t *testing.T) {
	d := testDB(t)
	tools, err := d.tools()
	if err != nil {
		t.Fatal(err)
	}
	res, err := tools.Call(context.Background(), "run_sql", map[string]any{"query": "SELECT id FROM trips"})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].Text
	if n := strings.Count(text, "\n"); n != maxRows+2 {
		t.Errorf("%d lines, want a header, %d rows and a note:\n%s", n, maxRows, text)
	}
	if !strings.Contains(text, "[50 of 2461 rows shown]") {
		t.Errorf("no note on the rows left out:\n%s", text)
	}
}

func TestRunCheckRefusesWhatCannotBeGraded(t *testing.T) {
	d := testDB(t)
	check := runCheck(d)
	for _, c := range []struct {
		text, want string
		left       int
	}{
		{"528 trips.", "no ```sql block", 5},
		{"```sql\nSELECT nope FROM trips\n```\n528.", "fails", 5},
		{"```sql\nSELECT COUNT(*) FROM trips t JOIN stations s ON s.id = t.start_station WHERE s.district = 'Old Town'\n```\n0.", "", 5},
		{"```sql\nSELECT SUM(fare_cents) FROM trips WHERE member_id = -1\n```\nnone.", "no rows", 5},
		{"```sql\nSELECT COUNT(*) FROM trips\n```\n2494 trips.", "", 5},
		{"528 trips.", "", 1},
	} {
		v, err := check(context.Background(), agent.TurnEndInfo{Text: c.text, StepsLeft: c.left})
		if err != nil {
			t.Fatal(err)
		}
		if c.want == "" && v.Continue != "" || c.want != "" && !strings.Contains(v.Continue, c.want) {
			t.Errorf("%q with %d steps left: got %q, want %q", c.text, c.left, v.Continue, c.want)
		}
	}
}

// drafts answers with the query its seed picks, so seeded draws can agree
// or split.
type drafts struct {
	queries []string
	calls   atomic.Int32
}

func (p *drafts) ProviderCapabilities() agent.Capabilities { return agent.Capabilities{Seed: true} }

func (p *drafts) turn(req agent.ProviderRequest) agent.StubTurn {
	p.calls.Add(1)
	i := 0
	if req.Seed != nil {
		i = *req.Seed % len(p.queries)
	}
	return agent.StubTurn{Deltas: []agent.Delta{
		{Kind: agent.DeltaText, Text: "```sql\n" + p.queries[i] + "\n```\nDone."},
		{Kind: agent.DeltaUsage, Usage: &agent.Usage{InputTokens: 100, OutputTokens: 10}},
		{Kind: agent.DeltaFinish, FinishReason: "stop"},
	}}
}

func (p *drafts) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(p.turn(req)).Stream(ctx, req)
}

func (p *drafts) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(p.turn(req)).Generate(ctx, req)
}

func TestVoteAsksTheFrontierOnlyOnASplit(t *testing.T) {
	d := testDB(t)
	const right, wrong, other = "SELECT 528", "SELECT 0", "SELECT 7"
	for _, c := range []struct {
		name    string
		queries []string
		asked   bool
	}{
		{"all agree", []string{right}, false},
		{"two of three agree", []string{right, right, wrong}, false},
		{"all differ", []string{wrong, other, "SELECT 9"}, true},
	} {
		base := &drafts{queries: c.queries}
		up := &drafts{queries: []string{right}}
		drive := vote(d, &escalation{provider: up, name: "big"})
		res, err := drive(context.Background(), agent.RunnerConfig{Provider: base, MaxSteps: 2}, eval.Scenario{Name: "q", Turns: []string{"How many?"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := base.calls.Load(); got != draws {
			t.Errorf("%s: %d drafts, want %d", c.name, got, draws)
		}
		if asked := up.calls.Load() > 0; asked != c.asked {
			t.Errorf("%s: frontier asked = %v, want %v", c.name, asked, c.asked)
		}
		turn := res[0].Turn
		if sql, _ := finalSQL(turn.Text); c.asked && sql != right || !c.asked && c.queries[0] == right && sql != right {
			t.Errorf("%s: answered %q", c.name, sql)
		}
		if got := turn.UsageByModel[""].InputTokens; got != 100*draws {
			t.Errorf("%s: drafts' input tokens = %d, want every draft's, %d", c.name, got, 100*draws)
		}
		if got := turn.UsageByModel["big"].InputTokens; c.asked && got != 100 || !c.asked && got != 0 {
			t.Errorf("%s: frontier's input tokens = %d", c.name, got)
		}
	}
}

// broken is a provider whose every call fails, as Gemini's did when it
// refused the seed field.
type broken struct{}

var errBroken = errors.New("HTTP 400: Unknown name \"seed\"")

func (broken) Stream(context.Context, agent.ProviderRequest) (agent.Stream, error) {
	return nil, errBroken
}

func (broken) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return nil, errBroken
}

// When every draft errors there is no vote to split, so the case fails
// with the drafts' error, and the frontier model isn't asked (#410).
func TestVoteFailsWhenEveryDraftErrors(t *testing.T) {
	up := &drafts{queries: []string{"SELECT 528"}}
	drive := vote(testDB(t), &escalation{provider: up, name: "big"})
	res, err := drive(context.Background(), agent.RunnerConfig{Provider: broken{}, MaxSteps: 2}, eval.Scenario{Name: "q", Turns: []string{"How many?"}})
	if err != nil {
		t.Fatal(err)
	}
	if up.calls.Load() != 0 {
		t.Errorf("frontier asked %d times, want 0", up.calls.Load())
	}
	if res[0].Err == nil || !strings.Contains(res[0].Err.Error(), "Unknown name") {
		t.Errorf("case error = %v, want the drafts' error", res[0].Err)
	}
}

// Every habit's wrong query gives other rows than the gold query, or
// fails, and the split question's drafts all differ, so the vote splits.
func TestEveryHabitIsWrong(t *testing.T) {
	d := testDB(t)
	for text, h := range habits {
		q := find(text)
		if q == nil {
			t.Errorf("habit for a question the eval lacks: %q", text)
			continue
		}
		want, err := d.query(context.Background(), q.gold)
		if err != nil {
			t.Fatal(err)
		}
		for _, sql := range append([]string{h.guess, h.naive, h.dialect}, h.drafts...) {
			if sql == "" {
				continue
			}
			if got, err := d.query(context.Background(), sql); err == nil && matches(got, want) {
				t.Errorf("%q: %s gives the gold rows", text, sql)
			}
		}
	}
	keys := map[string]bool{}
	for _, sql := range habits["How many trips did members on the student plan take from January to March 2025?"].drafts {
		r, err := d.query(context.Background(), sql)
		if err != nil {
			t.Fatal(err)
		}
		keys[r.key()] = true
	}
	if len(keys) != 3 {
		t.Errorf("the split question's drafts share rows: %d distinct, want 3", len(keys))
	}
}

// On the scripted model each step passes more than the one before, and
// the last passes every case.
func TestTheScriptedLadderClimbs(t *testing.T) {
	r, err := common.Climb(context.Background(), Agent(), common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{7, 9, 15, 17, 19, 20}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != want[i] {
			t.Errorf("%s passed %d, want %d", s.Step, s.Report.Passed, want[i])
		}
	}
	if t.Failed() {
		t.Log(r.Table())
	}
}

// Without a frontier model, the frontier step says what to set rather
// than run.
func TestTheFrontierStepNeedsAFrontier(t *testing.T) {
	l, stop, err := Ladder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	last := l.Steps[len(l.Steps)-1]
	if _, err := last.Configure(agent.RunnerConfig{}); err == nil || !strings.Contains(err.Error(), "MODELS=") {
		t.Errorf("configure = %v, want an error naming MODELS", err)
	}
}

// The BIRD ladder loads its database, every gold query runs, and on the
// stand-in, which answers with the gold query, every step passes every
// case. Its column names have spaces, so the sample rows quote them.
func TestTheBirdLadderRuns(t *testing.T) {
	a, err := Agent().WithLadder("bird")
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.Climb(context.Background(), a, common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Steps) != 6 {
		t.Fatalf("%d steps, want analyst's six", len(r.Steps))
	}
	for _, s := range r.Steps {
		if s.Err != "" || s.Report.Passed != 20 {
			t.Errorf("%s: %d of 20 passed, err %q\n%s", s.Step, s.Report.Passed, s.Err, r.Table())
		}
	}
}
