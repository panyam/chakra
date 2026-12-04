package longmemeval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/store"
)

const samplePath = "testdata/longmemeval_sample.json"

func TestDatasetAdapterUnconfiguredIsASkipNotAnError(t *testing.T) {
	t.Setenv(DataPathEnv, "")
	cases, err := DatasetAdapter{}.Load()
	if err != nil {
		t.Fatalf("an unset path must not error: %v", err)
	}
	if len(cases) != 0 {
		t.Fatalf("expected no cases, got %d", len(cases))
	}
}

func TestDatasetAdapterConfiguredButMissingIsAnError(t *testing.T) {
	t.Setenv(DataPathEnv, filepath.Join(t.TempDir(), "absent.json"))
	if _, err := (DatasetAdapter{}).Load(); err == nil {
		t.Fatal("a path that was set but does not exist must error, not skip: a typo would otherwise read as an unconfigured suite")
	}
}

func TestDatasetAdapterLoadsEveryInstance(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cases) != 3 {
		t.Fatalf("expected 3 cases, got %d", len(cases))
	}

	names := make([]string, 0, len(cases))
	for _, c := range cases {
		names = append(names, c.Scenario.Name)
		if len(c.Scenario.Turns) != 1 {
			t.Errorf("%s: expected exactly the question as the graded turn, got %d turns",
				c.Scenario.Name, len(c.Scenario.Turns))
		}
		if c.Scorers == nil {
			t.Errorf("%s: no scorers", c.Scenario.Name)
		}
	}
	if !strings.Contains(strings.Join(names, ","), "temporal-reasoning/") {
		t.Errorf("case names should carry question_type: %v", names)
	}
}

// TestDatasetMemoryModeSeedsTheStoreNotTheContext pins the default mode: the
// haystack goes into a MemoryStore for the agent to retrieve, not into the
// conversation. Seeding it into context instead would silently turn every run
// into the long-context benchmark.
func TestDatasetMemoryModeSeedsTheStoreNotTheContext(t *testing.T) {
	var stores []agent.MemoryStore
	newStore := func() (agent.MemoryStore, error) {
		s := store.NewInMemoryMemoryStore()
		stores = append(stores, s)
		return s, nil
	}
	cases, err := DatasetAdapter{Path: samplePath, NewStore: newStore}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	c := cases[0]

	if len(c.Scenario.History) != 0 {
		t.Errorf("memory mode must not seed conversation history, got %d messages", len(c.Scenario.History))
	}
	if c.Setup == nil {
		t.Fatal("memory mode must supply a setup that seeds the store")
	}
	st := setupFor(t, c)
	if st.Tools == nil {
		t.Fatal("memory mode must give the agent the memory tools")
	}
	if len(stores) != 1 {
		t.Fatalf("setup built %d stores, want 1", len(stores))
	}
	resp, err := stores[0].ListMemories(context.Background(), agent.ListMemoriesRequest{})
	if err != nil {
		t.Fatalf("ListMemories: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected one item per session (2), got %d", len(resp.Items))
	}
	var joined string
	for _, it := range resp.Items {
		joined += it.Item.Value
	}
	if !strings.Contains(joined, "border collie") {
		t.Errorf("the evidence turn did not reach the store: %q", joined)
	}
}

// setupFor runs a case's setup, which is where memory mode seeds its store.
func setupFor(t *testing.T, c eval.SuiteCase) eval.Setup {
	t.Helper()
	st, err := c.Setup(context.Background())
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	return st
}

// recalled reports whether the recall tool finds query in the memory a
// setup handed the agent.
func recalled(t *testing.T, st eval.Setup, query string) bool {
	t.Helper()
	res, err := st.Tools.Call(context.Background(), memory.RecallToolName, map[string]any{"query": query})
	if err != nil || res.IsError {
		t.Fatalf("recall: %v %+v", err, res)
	}
	text := res.Content[0].Text
	return !strings.HasPrefix(text, "no memories match") && strings.Contains(text, query)
}

// TestDatasetMemoryStoresAreNotShared pins that each scenario gets its own
// store. A shared one would let an earlier question's haystack answer a later
// one, and that leakage would score as memory working.
func TestDatasetMemoryStoresAreNotShared(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	a := setupFor(t, cases[0])
	b := setupFor(t, cases[1])
	has := func(st eval.Setup) bool { return recalled(t, st, "border collie") }

	if !has(a) {
		t.Error("the first question's store should hold its own haystack")
	}
	if has(b) {
		t.Error("a later question's store contained an earlier question's haystack")
	}
}

// TestDatasetLongContextModeSeedsHistory pins the opt-in mode and that roles
// survive the mapping. An assistant turn replayed as a user message rewrites
// who said the evidence.
func TestDatasetLongContextModeSeedsHistory(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath, LongContext: true}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	c := cases[0]

	if c.Scenario.NewMemoryStore != nil || c.Setup != nil {
		t.Error("long-context mode must not also build a memory store")
	}
	if len(c.Scenario.History) != 4 {
		t.Fatalf("expected 4 seeded messages across 2 sessions, got %d", len(c.Scenario.History))
	}
	if c.Scenario.History[0].Role != agent.RoleUser || c.Scenario.History[1].Role != agent.RoleAssistant {
		t.Errorf("roles did not survive the mapping: %+v", c.Scenario.History[:2])
	}
	if !strings.Contains(c.Scenario.History[0].Text, "2023/05/02") {
		t.Errorf("the session date should prefix its first turn for temporal questions: %q", c.Scenario.History[0].Text)
	}
}

// TestDatasetQuestionDateReachesInstructions pins that "today" is supplied.
// Without it every relative date in a temporal question is unanswerable for
// reasons that have nothing to do with memory.
func TestDatasetQuestionDateReachesInstructions(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, c := range cases {
		if !strings.Contains(c.Scenario.Instructions, "Today's date is") {
			t.Fatalf("%s: instructions carry no question date", c.Scenario.Name)
		}
	}
}

// TestDatasetAbstentionIsGradedOnTheOppositeProperty pins that an _abs
// instance is graded on declining rather than against a reference answer.
// Grading it against a reference would score a confident fabrication as
// correct whenever it happened to match.
func TestDatasetAbstentionIsGradedOnTheOppositeProperty(t *testing.T) {
	var abs Instance
	for _, inst := range loadFixture(t) {
		if inst.Abstention() {
			abs = inst
		}
	}
	if abs.QuestionID == "" {
		t.Fatal("fixture has no abstention instance")
	}
	rubric := rubricFor(abs)
	if !strings.Contains(rubric, "declines") {
		t.Errorf("abstention rubric should require a refusal: %q", rubric)
	}
	if strings.Contains(rubric, "reference answer") {
		t.Errorf("abstention rubric must not grade against a reference answer: %q", rubric)
	}
}

func TestDatasetLimit(t *testing.T) {
	t.Run("struct field", func(t *testing.T) {
		cases, err := DatasetAdapter{Path: samplePath, Limit: 2}.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(cases) != 2 {
			t.Fatalf("expected 2, got %d", len(cases))
		}
	})

	t.Run("env var", func(t *testing.T) {
		t.Setenv(LimitEnv, "1")
		cases, err := DatasetAdapter{Path: samplePath}.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(cases) != 1 {
			t.Fatalf("expected 1, got %d", len(cases))
		}
	})

	t.Run("garbage env var is an error", func(t *testing.T) {
		t.Setenv(LimitEnv, "lots")
		if _, err := (DatasetAdapter{Path: samplePath}).Load(); err == nil {
			t.Fatal("an unparseable limit should error rather than being ignored")
		}
	})
}

func TestDatasetTypeFilter(t *testing.T) {
	cases, err := DatasetAdapter{
		Path:  samplePath,
		Types: func(qt string) bool { return qt == "temporal-reasoning" },
	}.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 {
		t.Fatalf("expected only the temporal case, got %d", len(cases))
	}
}

// TestDatasetStrictValidation compensates for not being able to run this
// against the real corpus. Every case here is a shape that would otherwise
// produce a scenario that runs and grades nothing, so each must be a named
// error rather than a skipped or empty case.
func TestDatasetStrictValidation(t *testing.T) {
	base := loadFixture(t)[0]

	mutate := func(f func(*Instance)) string {
		inst := base
		f(&inst)
		b, err := json.Marshal([]Instance{inst})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "mutated.json")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	cases := map[string]struct {
		mutate func(*Instance)
		want   string
	}{
		"no question_id": {func(i *Instance) { i.QuestionID = "" }, "question_id"},
		"no question":    {func(i *Instance) { i.Question = "" }, "question"},
		"no answer":      {func(i *Instance) { i.Answer = "" }, "answer"},
		"no sessions":    {func(i *Instance) { i.HaystackSessions = nil }, "haystack_sessions"},
		// Trim the parallel arrays too, or the length checks fire first and
		// this asserts a different rule than its name claims.
		"empty sessions": {func(i *Instance) {
			i.HaystackSessions = [][]Turn{{}}
			i.HaystackDates = i.HaystackDates[:1]
			i.HaystackSessionIDs = i.HaystackSessionIDs[:1]
		}, "no turns"},
		"unknown role":    {func(i *Instance) { i.HaystackSessions[0][0].Role = "system" }, "unknown role"},
		"date count skew": {func(i *Instance) { i.HaystackDates = []string{"only-one"} }, "haystack_dates"},
		"id count skew":   {func(i *Instance) { i.HaystackSessionIDs = []string{"only-one"} }, "haystack_session_ids"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := DatasetAdapter{Path: mutate(tc.mutate)}.Load()
			if err == nil {
				t.Fatalf("expected a named error, got none")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should name %q, got %v", tc.want, err)
			}
		})
	}
}

// TestDatasetAbstentionMayOmitAnswer pins the one exemption to the above: an
// abstention instance has nothing to answer with, so an empty answer is
// meaningful rather than malformed.
func TestDatasetAbstentionMayOmitAnswer(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath}.Load()
	if err != nil {
		t.Fatalf("the fixture's abstention instance has an empty answer and must load: %v", err)
	}
	if len(cases) != 3 {
		t.Fatalf("expected all 3 instances, got %d", len(cases))
	}
}

func TestDatasetRejectsNonArrayJSON(t *testing.T) {
	p := filepath.Join(t.TempDir(), "object.json")
	if err := os.WriteFile(p, []byte(`{"question_id":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := DatasetAdapter{Path: p}.Load()
	if err == nil || !strings.Contains(err.Error(), "JSON array") {
		t.Fatalf("expected an error naming the expected shape, got %v", err)
	}
}

// TestDatasetRunsThroughSuite feeds the adapter's cases straight into
// eval.Suite with no glue.
func TestDatasetRunsThroughSuite(t *testing.T) {
	cases, err := DatasetAdapter{Path: samplePath}.Load()
	if err != nil {
		t.Fatal(err)
	}
	turns := make([]chakratest.StubTurn, 0, 16)
	for range cap(turns) {
		turns = append(turns, chakratest.StubTurn{Text: "stub answer"})
	}
	report := eval.Suite{
		Config: agent.RunnerConfig{Provider: chakratest.NewStubProvider(turns...)},
		Cases:  cases,
	}.Run(context.Background())

	if report.Total != len(cases) {
		t.Fatalf("suite ran %d of %d", report.Total, len(cases))
	}
	// Every case is rubric-graded, so without the eval_llm tag every one is
	// Ungradeable rather than passing on a stub answer.
	if report.Passed != 0 {
		t.Errorf("no case should pass untagged:\n%s", report)
	}
	for _, c := range report.Cases {
		if c.RunErr != "" {
			t.Errorf("%s failed to run: %s", c.Case, c.RunErr)
		}
	}
}

func loadFixture(t *testing.T) []Instance {
	t.Helper()
	raw, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatal(err)
	}
	var out []Instance
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// withAnswer returns the fixture's first instance as JSON with its answer
// replaced by raw, which may be any JSON value.
func withAnswer(t *testing.T, raw string) []byte {
	t.Helper()
	b, err := json.Marshal(loadFixture(t)[0])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	fields["answer"] = json.RawMessage(raw)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The released oracle file writes counting answers ("how many ...") as JSON
// integers, 32 of its 500 (#342).
func TestDatasetLoadsANumericAnswerAsItsText(t *testing.T) {
	second, err := json.Marshal(loadFixture(t)[1])
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "numeric.json")
	file := "[" + string(withAnswer(t, "3")) + "," + string(second) + "]"
	if err := os.WriteFile(p, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}

	cases, err := DatasetAdapter{Path: p}.Load()
	if err != nil {
		t.Fatalf("a numeric answer must load: %v", err)
	}
	if len(cases) != 2 {
		t.Fatalf("expected 2 cases, got %d", len(cases))
	}

	var inst Instance
	if err := json.Unmarshal(withAnswer(t, "3"), &inst); err != nil {
		t.Fatal(err)
	}
	if got := rubricFor(inst); !strings.Contains(got, "The reference answer is: 3\n") {
		t.Errorf("the rubric must carry the number as text, got %q", got)
	}
}

func TestDatasetAnswerShapes(t *testing.T) {
	for raw, want := range map[string]string{
		`"Lisbon"`: "Lisbon",
		`3`:        "3",
		`2.5`:      "2.5",
		`1e3`:      "1e3",
		`-4`:       "-4",
		// null decodes as absent, as it did before #342, and validate
		// decides whether absent is allowed.
		`null`: "",
	} {
		var inst Instance
		if err := json.Unmarshal(withAnswer(t, raw), &inst); err != nil {
			t.Errorf("answer %s: %v", raw, err)
			continue
		}
		if inst.Answer != want {
			t.Errorf("answer %s: got %q, want %q", raw, inst.Answer, want)
		}
		if inst.QuestionID == "" || len(inst.HaystackSessions) == 0 {
			t.Errorf("answer %s: the other fields must still decode, got %+v", raw, inst)
		}
	}

	for _, raw := range []string{`true`, `{}`, `[]`} {
		var inst Instance
		err := json.Unmarshal(withAnswer(t, raw), &inst)
		if err == nil {
			t.Errorf("answer %s: expected an error, got answer %q", raw, inst.Answer)
			continue
		}
		if !strings.Contains(err.Error(), "answer") {
			t.Errorf("answer %s: the error must name the field, got %v", raw, err)
		}
	}
}
