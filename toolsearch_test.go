package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// searchRig is a Runner with a ToolSearch over an order tool, a mail tool, a
// pinned tool and some decoys.
type searchRig struct {
	stub   *StubProvider
	runner *Runner
	ran    []string
	events []Event
}

func newSearchRig(t *testing.T, cfg RunnerConfig, turns ...StubTurn) *searchRig {
	t.Helper()
	rig := &searchRig{stub: NewStubProvider(turns...)}
	src := NewFuncSource()
	add := func(name, description string) {
		err := AddFunc(src, name, description, func(context.Context, struct{}) (string, error) {
			rig.ran = append(rig.ran, name)
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("get_time", "The current time.")
	add("refund_order", "Give a customer their money back for one order.")
	add("send_email", "Send an email to a customer.")
	for i := range 20 {
		add(fmt.Sprintf("decoy_%d", i), "Rotate a widget.")
	}
	all := NewMultiSource()
	ts, err := NewToolSearch(ToolSearchConfig{Tools: all, Pinned: func(d core.ToolDef) bool { return d.Name == "get_time" }})
	if err != nil {
		t.Fatal(err)
	}
	if err := all.Add("app", src); err != nil {
		t.Fatal(err)
	}
	if err := all.Add("search", ts); err != nil {
		t.Fatal(err)
	}
	cfg.Provider, cfg.Tools = rig.stub, all
	cfg.StepStages = append(cfg.StepStages, ts.StepStage())
	cfg.ToolMiddleware = []ToolMiddleware{ts.WrapToolCall}
	if rig.runner, err = NewRunner(cfg); err != nil {
		t.Fatal(err)
	}
	return rig
}

func (r *searchRig) run(t *testing.T, history ...Message) *TurnResult {
	t.Helper()
	res, err := r.runner.Run(context.Background(), append(history, Message{Role: RoleUser, Text: "go"}), func(e Event) { r.events = append(r.events, e) })
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// offered is the tool names each model call had, in order.
func (r *searchRig) offered() []string {
	var out []string
	for _, req := range r.stub.Requests() {
		var names []string
		for _, d := range req.Tools {
			names = append(names, d.Name)
		}
		out = append(out, strings.Join(names, " "))
	}
	return out
}

func callTurn(name, args string) StubTurn {
	return StubTurn{ToolCalls: []ToolCall{{ID: "c-" + name, Name: name, Args: core.NewRawJSON([]byte(args))}}}
}

func TestToolSearchLoadsAMatchForTheRestOfTheTurn(t *testing.T) {
	rig := newSearchRig(t, RunnerConfig{},
		callTurn(SearchToolsName, `{"query":"refund an order"}`),
		callTurn("refund_order", `{}`),
		StubTurn{Text: "done"},
		StubTurn{Text: "next turn"},
	)
	res := rig.run(t)
	rig.run(t, res.Messages...)
	want := []string{
		"get_time search_tools",
		"get_time search_tools refund_order",
		"get_time search_tools refund_order",
		"get_time search_tools",
	}
	if got := rig.offered(); !slices.Equal(got, want) {
		t.Errorf("offered per model call:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Equal(rig.ran, []string{"refund_order"}) {
		t.Errorf("ran %v, want the refund", rig.ran)
	}
}

func TestToolSearchKeepsEarlierFindsInPlace(t *testing.T) {
	rig := newSearchRig(t, RunnerConfig{},
		callTurn(SearchToolsName, `{"query":"refund"}`),
		callTurn(SearchToolsName, `{"query":"send email, refund"}`),
		StubTurn{Text: "done"},
	)
	rig.run(t)
	got := rig.offered()
	if want := "get_time search_tools refund_order send_email"; got[2] != want {
		t.Errorf("third call offered %q, want %q", got[2], want)
	}
}

func TestToolSearchRefusesAnUnloadedToolAtNoCost(t *testing.T) {
	for _, name := range []string{"refund_order", "made_up_tool"} {
		rig := newSearchRig(t, RunnerConfig{}, callTurn(name, `{}`), StubTurn{Text: "done"})
		res := rig.run(t)
		if len(rig.ran) != 0 {
			t.Errorf("%s: ran %v, want no call to run", name, rig.ran)
		}
		if res.Steps != 1 || res.FreeRefusals != 1 {
			t.Errorf("%s: %d steps and %d free refusals, want 1 and 1", name, res.Steps, res.FreeRefusals)
		}
		if text := res.Messages[1].Text; !strings.Contains(text, name) || !strings.Contains(text, SearchToolsName) {
			t.Errorf("%s: the model read %q, want the tool and %s in it", name, text, SearchToolsName)
		}
	}
}

// A stage that runs after the search may hide a pinned tool. That isn't the
// search's business, so the call runs as it does without one.
func TestToolSearchLetsAHiddenPinnedToolRun(t *testing.T) {
	hide := StepStage{Name: "hide", Scope: ScopeRequest, Run: func(_ context.Context, _ StepInfo, v StepView) (StepView, error) {
		v.Tools = nil
		return v, nil
	}}
	rig := newSearchRig(t, RunnerConfig{}, callTurn("get_time", `{}`), StubTurn{Text: "done"})
	rig.runner.cfg.StepStages = append(rig.runner.cfg.StepStages, hide)
	rig.run(t)
	if !slices.Equal(rig.ran, []string{"get_time"}) {
		t.Errorf("ran %v, want get_time", rig.ran)
	}
}

func TestToolSearchSurvivesCompaction(t *testing.T) {
	rig := newSearchRig(t, RunnerConfig{Compactor: dropAllButLast{}},
		callTurn(SearchToolsName, `{"query":"refund"}`),
		callTurn("get_time", `{}`),
		StubTurn{Text: "done"},
	)
	rig.run(t)
	if got := rig.offered()[2]; !strings.Contains(got, "refund_order") {
		t.Errorf("after compaction the model was offered %q, want refund_order in it", got)
	}
}

type dropAllButLast struct{}

func (dropAllButLast) Compact(_ context.Context, msgs []Message) ([]Message, error) {
	return msgs[len(msgs)-1:], nil
}

func TestToolSearchRanking(t *testing.T) {
	tools := []core.ToolDef{
		{Name: "calendar_create_event", Description: "Create a calendar event and email the guests."},
		{Name: "helpdesk_sendEmail", Description: "Send a message to the customer on a ticket."},
		{Name: "crm_list_orders", Description: "List orders, newest first."},
		{Name: "crm_refund", Description: "Return the money for an order."},
		{Name: "wiki_search", Description: "Search the wiki. It covers refunds, orders and email."},
	}
	for query, want := range map[string]string{
		"send an email to a customer":   "helpdesk_sendEmail",
		"refunds":                       "crm_refund",
		"list the customer's orders":    "crm_list_orders",
		"load crm_list_orders":          "crm_list_orders",
		"schedule a calendar event":     "calendar_create_event",
		"the":                           "",
		"translate Welsh into Estonian": "",
	} {
		ts, err := NewToolSearch(ToolSearchConfig{Tools: hintSource(tools), Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if found := ts.match(tools, query); len(found) > 0 {
			got = found[0].Name
		}
		if got != want {
			t.Errorf("%q found %q, want %q", query, got, want)
		}
	}
}

func TestToolSearchAnswersABadQuery(t *testing.T) {
	ts, err := NewToolSearch(ToolSearchConfig{Tools: hintSource{{Name: "refund"}}})
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{"  ": "empty", "zebra": "No tool matches", "refund": "- refund"} {
		res, err := ts.Call(context.Background(), SearchToolsName, map[string]any{"query": query})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Content[0].Text, want) {
			t.Errorf("%q answered %q, want %q in it", query, res.Content[0].Text, want)
		}
	}
}

// A jsonschema tag drops prose without an error (#428), so this checks what
// the model is sent.
func TestToolSearchDescribesItsQuery(t *testing.T) {
	ts, err := NewToolSearch(ToolSearchConfig{Tools: hintSource{}})
	if err != nil {
		t.Fatal(err)
	}
	defs, err := ts.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(defs[0].InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "refund an order") {
		t.Errorf("the query has no description in %s", raw)
	}
}

func TestNewToolSearchRefusesABadConfig(t *testing.T) {
	for _, cfg := range []ToolSearchConfig{{}, {Tools: hintSource{}, Limit: -1}} {
		if _, err := NewToolSearch(cfg); err == nil {
			t.Errorf("%+v: no error", cfg)
		}
	}
}
