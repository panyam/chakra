package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// noteRun is a Runner over a guarded sheet, with the guard's stage.
func noteRun(t *testing.T, s *sheet, turns ...StubTurn) (*Runner, *StubProvider) {
	t.Helper()
	g := s.guarded(t)
	model := NewStubProvider(turns...)
	r, err := NewRunner(RunnerConfig{Provider: model, Tools: g, StepStages: []StepStage{g.StepStage()}})
	if err != nil {
		t.Fatal(err)
	}
	return r, model
}

func setCall(id, base, cell, text string) ToolCall {
	args, _ := json.Marshal(map[string]any{"base_version": base, "cell": cell, "text": text})
	return ToolCall{ID: id, Name: "set", Args: core.NewRawJSON(args)}
}

// seenAt is a history in which the model read the sheet at version.
func seenAt(version string) []Message {
	return []Message{
		{Role: RoleUser, Text: "look"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "p0", Name: "peek", Args: core.NewRawJSON([]byte(`{}`))}}},
		{Role: RoleTool, ToolCallID: "p0", Text: "version: " + version},
		{Role: RoleUser, Text: "go on"},
	}
}

func notes(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Role == RoleSystem {
			out = append(out, m.Text)
		}
	}
	return out
}

func last(p *StubProvider) []Message {
	reqs := p.Requests()
	return reqs[len(reqs)-1].Messages
}

// The user changes b after the agent's first edit has finished. The next
// request has to say so, and an edit to b from the note's version then runs.
func TestStepStageTellsTheModelBeforeItsNextCall(t *testing.T) {
	s := newSheet()
	r, model := noteRun(t, s,
		StubTurn{ToolCalls: []ToolCall{setCall("1", "v0", "a", "mine")}},
		StubTurn{ToolCalls: []ToolCall{setCall("2", "v2", "b", "mine")}},
		StubTurn{Text: "ok"},
	)
	history := seenAt("v0")
	res, err := r.Run(context.Background(), history, func(e Event) {
		if e.Kind == EventToolEnd && e.ToolCall.ID == "1" {
			s.set("user", "b", "theirs")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	got := notes(model.Requests()[1].Messages)
	if len(got) != 1 || !strings.Contains(got[0], "user: b = theirs") || !strings.HasSuffix(got[0], "version: v2") {
		t.Fatalf("before its second call the model read %q", got)
	}
	if s.cells["b"] != "mine" {
		t.Errorf("the edit was held, though the model had read about the change: b is %q", s.cells["b"])
	}
	if n := notes(model.Requests()[2].Messages); len(n) != 1 {
		t.Errorf("the note was repeated: %q", n)
	}
	if n := notes(res.Messages); len(n) != 1 {
		t.Errorf("the turn's record has the notes %q, want the one", n)
	}
}

func TestStepStageIsSilentWithNothingNew(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*sheet)
		history []Message
		call    *ToolCall
	}{
		{"nothing changed", func(*sheet) {}, seenAt("v0"), nil},
		{"only the agent changed it", func(s *sheet) { s.set(DocAuthorAgent, "a", "mine") }, seenAt("v0"), nil},
		{"the model has read no version", func(s *sheet) { s.set("user", "a", "theirs") }, []Message{{Role: RoleUser, Text: "version: v0"}}, nil},
		{"an edit's result already listed it", func(s *sheet) {
			s.beforeWrite = func() { s.set("user", "b", "theirs") }
		}, seenAt("v0"), &[]ToolCall{setCall("1", "v0", "a", "mine")}[0]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSheet()
			tc.prepare(s)
			turns := []StubTurn{{Text: "ok"}}
			if tc.call != nil {
				turns = append([]StubTurn{{ToolCalls: []ToolCall{*tc.call}}}, turns...)
			}
			r, model := noteRun(t, s, turns...)
			if _, err := r.Run(context.Background(), tc.history, nil); err != nil {
				t.Fatal(err)
			}
			if n := notes(last(model)); len(n) != 0 {
				t.Errorf("the model read %q", n)
			}
		})
	}
}

// A cancelled turn's messages are dropped from the history. The next turn has
// to tell the model again, so the stage can't remember that it told it once.
func TestStepStageTellsTheModelAgainAfterARollback(t *testing.T) {
	s := newSheet()
	s.set("user", "a", "theirs")
	r, model := noteRun(t, s, StubTurn{Text: "one"}, StubTurn{Text: "two"})
	for range 2 {
		if _, err := r.Run(context.Background(), seenAt("v0"), nil); err != nil {
			t.Fatal(err)
		}
		if n := notes(last(model)); len(n) != 1 {
			t.Errorf("the model read %q, want one note", n)
		}
	}
}

// A document that restarted without its changes knows none of the old
// versions. The model is told once to read it again.
func TestStepStageSaysWhenTheChangesAreLost(t *testing.T) {
	s := newSheet()
	r, model := noteRun(t, s,
		StubTurn{ToolCalls: []ToolCall{setCall("1", "v9", "a", "mine")}},
		StubTurn{Text: "ok"},
	)
	if _, err := r.Run(context.Background(), seenAt("v9"), nil); err != nil {
		t.Fatal(err)
	}
	if n := notes(last(model)); len(n) != 1 || !strings.Contains(n[0], "Read it again") {
		t.Errorf("the model read %q", n)
	}
	if s.writes > 0 {
		t.Error("the edit ran")
	}
}

func TestStepStageSaysWhichChangesBeatTheRequest(t *testing.T) {
	s := newSheet()
	s.set("user", "a", "old")
	s.set("user", "b", "new")
	s.changes[1].AfterRequest = true
	note := s.guarded(t).note(context.Background(), seenAt("v0"))
	if !strings.Contains(note, "a = old\n") || !strings.Contains(note, "b = new (after the user's request") {
		t.Errorf("got %q", note)
	}
}

func TestWhichVersionTheModelLastSaw(t *testing.T) {
	call := func(id, tool string) Message {
		return Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: tool}}}
	}
	result := func(id, text string) Message { return Message{Role: RoleTool, ToolCallID: id, Text: text} }
	for _, tc := range []struct {
		name string
		msgs []Message
		want string
	}{
		{"another tool's version", []Message{call("1", "set"), result("1", "version: v1"), call("2", "npm"), result("2", "version: 4.2.0")}, "[v1]"},
		{"a tool offered as id/name", []Message{call("1", "sheet/set"), result("1", "version: v1")}, "[v1]"},
		{"JSON", []Message{call("1", "peek"), result("1", `{"version":"v3","text":"x"}`)}, "[v3]"},
		{"a text that looks like the field", []Message{call("1", "peek"), result("1", `{"text":"\"version\":\"v9\"","version":"v3"}`)}, "[v3]"},
		{"a text after the field", []Message{call("1", "peek"), result("1", `{"version":"v3","text":"\"version\":\"v9\""}`)}, "[v3]"},
		{"one reply's results", []Message{call("0", "set"), result("0", "version: v1"),
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "set"}, {ID: "2", Name: "set"}}}, result("1", "version: v3"), result("2", "version: v2")}, "[v2 v3]"},
	} {
		if got := fmt.Sprint(newSheet().guarded(t).lastVersions(context.Background(), tc.msgs)); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

// Of one reply's results, the newest lists every change behind it. An older
// one must not bring a change back as news, wherever it comes in the reply.
func TestStepStageReadsTheNewestOfOneReplysResults(t *testing.T) {
	s := newSheet()
	s.set("user", "b", "theirs")
	s.set(DocAuthorAgent, "a", "mine")
	for _, versions := range [][2]string{{"v2", "v0"}, {"v0", "v2"}} {
		msgs := []Message{
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "set"}, {ID: "2", Name: "set"}}},
			{Role: RoleTool, ToolCallID: "1", Text: "version: " + versions[0]},
			{Role: RoleTool, ToolCallID: "2", Text: "version: " + versions[1]},
		}
		if note := s.guarded(t).note(context.Background(), msgs); note != "" {
			t.Errorf("results in the order %v: got %q", versions, note)
		}
	}
}
