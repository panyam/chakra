package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func TestATurnIDGivesEachMessageAndItsEventsAnID(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "lookup", "looks up", func(ctx context.Context, in struct {
		Key string `json:"key"`
	}) (string, error) {
		return "value-for-" + in.Key, nil
	})
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "lookup", Args: core.NewRawJSON(json.RawMessage(`{"key":"x"}`))}}},
		StubTurn{Text: "The value is value-for-x."},
	)
	emit, events := collectEvents()

	res, err := newRunner(t, stub, src).RunTurn(context.Background(), TurnRequest{
		History: []Message{{Role: RoleUser, Text: "get x"}}, Emit: emit, TurnID: "t1",
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, m := range res.Messages {
		got = append(got, string(m.Role)+" "+m.ID)
	}
	if want := "[assistant t1.1 tool t1.2 assistant t1.3]"; fmt.Sprint(got) != want {
		t.Fatalf("messages = %v, want %s", got, want)
	}

	var evs []string
	for _, ev := range *events {
		evs = append(evs, string(ev.Kind)+" "+ev.MessageID)
	}
	want := "[turn-begin  step t1.1 tool-begin t1.2 tool-end t1.2 text-delta t1.3 step t1.3 turn-end ]"
	if fmt.Sprint(evs) != want {
		t.Fatalf("events = %v\nwant     %s", evs, want)
	}
}

func TestATurnWithoutATurnIDGivesNoIDs(t *testing.T) {
	stub := NewStubProvider(StubTurn{Text: "hi"})
	emit, events := collectEvents()
	res, err := newRunner(t, stub, nil).Run(context.Background(), []Message{{Role: RoleUser, Text: "hello"}}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if id := res.Messages[0].ID; id != "" {
		t.Errorf("message id %q, want none", id)
	}
	for _, ev := range *events {
		if ev.MessageID != "" {
			t.Errorf("%s event has message id %q, want none", ev.Kind, ev.MessageID)
		}
	}
}

func TestATeamGivesEachHopItsOwnIDs(t *testing.T) {
	triage := NewStubProvider(transferCall("c1", "specialist"))
	specialist := NewStubProvider(StubTurn{Text: "answer"})
	team, err := NewTeam(TeamConfig{
		Start: "triage",
		Members: []TeamMember{
			{Name: "triage", Config: RunnerConfig{Provider: triage}, HandoffTo: []string{"specialist"}},
			{Name: "specialist", Config: RunnerConfig{Provider: specialist}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := team.RunTurn(context.Background(), []Message{{Role: RoleUser, Text: "help"}}, "t1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range res.Messages {
		got = append(got, m.ID)
	}
	if want := "[t1.1 t1.2 t1.h2.1]"; fmt.Sprint(got) != want {
		t.Fatalf("ids = %v, want %s", got, want)
	}
}
