package longmemeval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/mcpkit/core"
)

// searchMem builds a retrieval memory over sessions, ingested in order.
func searchMem(t *testing.T, sessions ...Session) SessionMemory {
	t.Helper()
	m, err := NewSearchMemory()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if u, err := m.Ingest(context.Background(), s); err != nil || u != nil {
			t.Fatalf("ingest %s: usage %v, err %v; want no usage and no error", s.ID, u, err)
		}
	}
	return m
}

// call runs one of the memory's tools and returns its text and error flag.
func call(t *testing.T, m SessionMemory, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := m.Tools().Call(context.Background(), name, args)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		b.WriteString(c.Text)
	}
	return b.String(), res.IsError
}

func petSessions() []Session {
	return []Session{
		{ID: "s-a", Date: "2023/05/01 (Mon) 10:00", Turns: []Turn{
			{Role: "user", Content: "I took the dog to the park and the dog loved the park."},
			{Role: "assistant", Content: "That sounds like a lovely day at the park."},
		}},
		{ID: "s-b", Date: "2023/05/09 (Tue) 18:30", Turns: []Turn{
			{Role: "user", Content: "My new kitten is named Biscuit."},
			{Role: "assistant", Content: "Biscuit is a great name."},
		}},
		{ID: "s-c", Turns: []Turn{
			{Role: "user", Content: "The weather was nice, so I went to the beach."},
		}},
	}
}

// A rare term outweighs a common one. "the" appears in most messages, and
// "kitten" in one, so the kitten message ranks first for "the kitten".
func TestSearchRanksARareTermAboveACommonOne(t *testing.T) {
	m := searchMem(t, petSessions()...)
	got, isErr := call(t, m, SearchMessagesTool, map[string]any{"query": "the kitten"})
	if isErr {
		t.Fatalf("search failed: %s", got)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	want := "[s-b · 2023/05/09 (Tue) 18:30] user: My new kitten is named Biscuit."
	if lines[0] != want {
		t.Errorf("first hit = %q\nwant        %q", lines[0], want)
	}
	if len(lines) != 4 {
		t.Errorf("%d hits, want the 4 messages that hold \"the\" or \"kitten\":\n%s", len(lines), got)
	}
}

func TestSearchCapsHitsAndFormatsAnUndatedSession(t *testing.T) {
	m := searchMem(t, petSessions()...)
	got, _ := call(t, m, SearchMessagesTool, map[string]any{"query": "beach the", "limit": 1})
	if got != "[s-c] user: The weather was nice, so I went to the beach.\n" {
		t.Errorf("got %q", got)
	}
}

func TestSearchWithNoMatchOrNoWords(t *testing.T) {
	m := searchMem(t, petSessions()...)
	if got, isErr := call(t, m, SearchMessagesTool, map[string]any{"query": "giraffe"}); isErr || got != `No messages match "giraffe".` {
		t.Errorf("no match: %q, error %v", got, isErr)
	}
	if got, isErr := call(t, m, SearchMessagesTool, map[string]any{"query": " ?! "}); !isErr {
		t.Errorf("a query with no words should be a tool error, got %q", got)
	}
}

func TestSearchLimitDefaultsTo10AndStopsAt50(t *testing.T) {
	turns := make([]Turn, 60)
	for i := range turns {
		turns[i] = Turn{Role: "user", Content: fmt.Sprintf("note %d about tea", i)}
	}
	m := searchMem(t, Session{ID: "s", Turns: turns})
	for _, tc := range []struct {
		limit any
		want  int
	}{{nil, 10}, {5, 5}, {500, 50}} {
		args := map[string]any{"query": "tea"}
		if tc.limit != nil {
			args["limit"] = tc.limit
		}
		got, _ := call(t, m, SearchMessagesTool, args)
		if n := strings.Count(got, "\n"); n != tc.want {
			t.Errorf("limit %v: %d hits, want %d", tc.limit, n, tc.want)
		}
	}
}

func TestReadSessionReturnsTheWholeSessionOrAToolError(t *testing.T) {
	m := searchMem(t, petSessions()...)
	got, isErr := call(t, m, ReadSessionTool, map[string]any{"id": "s-b"})
	want := "Session s-b\nConversation on 2023/05/09 (Tue) 18:30\n" +
		"user: My new kitten is named Biscuit.\n" +
		"assistant: Biscuit is a great name.\n"
	if isErr || got != want {
		t.Errorf("got %q, error %v\nwant %q", got, isErr, want)
	}
	if got, isErr := call(t, m, ReadSessionTool, map[string]any{"id": "s-z"}); !isErr || !strings.Contains(got, "s-z") {
		t.Errorf("unknown id: %q, error %v; want a tool error naming it", got, isErr)
	}
}

// Through the adapter, the agent gets the arm's instructions with the
// question's date, searches, reads a session, and answers. The arm spends
// nothing to set up.
func TestSearchArmAnswersThroughTheSuite(t *testing.T) {
	inst := Instance{
		QuestionID:         "q1",
		QuestionType:       "single-session-user",
		Question:           "What is my kitten called?",
		QuestionDate:       "2023/06/01 (Thu) 09:00",
		HaystackSessionIDs: []string{"s-a", "s-b"},
		HaystackDates:      []string{"2023/05/01 (Mon) 10:00", "2023/05/09 (Tue) 18:30"},
		HaystackSessions:   [][]Turn{petSessions()[0].Turns, petSessions()[1].Turns},
	}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: SearchMessagesTool, Args: core.NewRawJSON(json.RawMessage(`{"query":"kitten"}`))}}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c2", Name: ReadSessionTool, Args: core.NewRawJSON(json.RawMessage(`{"id":"s-b"}`))}}},
		chakratest.StubTurn{Text: "Biscuit"},
	)
	sc := DatasetAdapter{Arm: SearchArm()}.caseFor(inst)
	sc.Scorers = func(agent.Provider) []eval.Scorer {
		return []eval.Scorer{eval.ToolCalled(SearchMessagesTool), eval.ToolCalled(ReadSessionTool), eval.Contains("Biscuit")}
	}
	report := eval.Suite{Config: agent.RunnerConfig{Provider: stub}, Cases: []eval.SuiteCase{sc}}.Run(context.Background())

	c := report.Cases[0]
	if !c.Pass {
		t.Fatalf("case failed: %+v", c)
	}
	if len(c.SetupUsage) != 0 {
		t.Errorf("setup usage %+v, want none", c.SetupUsage)
	}
	req := stub.Requests()[0]
	if !strings.Contains(req.Instructions, SearchMessagesTool) || !strings.Contains(req.Instructions, inst.QuestionDate) ||
		strings.Contains(req.Instructions, "remember") {
		t.Errorf("instructions = %q; want the search tools and the date, and not memory mode's tools", req.Instructions)
	}
	second := stub.Requests()[1].Messages
	if hit := second[len(second)-1].Text; !strings.HasPrefix(hit, "[s-b · 2023/05/09 (Tue) 18:30] user: My new kitten") {
		t.Errorf("search result = %q", hit)
	}
}
