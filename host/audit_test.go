package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

func TestAuditHasOneRecordPerCall(t *testing.T) {
	st := store.NewInMemoryRunStore()
	cfg := offlineConfig()
	app := auditSession(t, st, cfg,
		calls(
			toolCall("c1", "read", `{}`),
			toolCall("c2", "send", `{"to":"ok@x"}`),
			toolCall("c4", "wipe", `{}`),
			toolCall("c5", "crash", `{}`),
		),
		// In a step of its own, since a no holds the step's other writes.
		calls(toolCall("c3", "send", `{"to":"no@x"}`)),
		calls(toolCall("c6", "nosuch", `{}`)),
		chakratest.StubTurn{Text: "done"},
		// The next turn reuses an id, as some providers do.
		calls(toolCall("c1", "send", `{"to":"ok@y"}`)),
		chakratest.StubTurn{Text: "done"},
	)
	for _, text := range []string{"do it", "again"} {
		if err := app.RunTurn(context.Background(), text); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := AuditRecords(context.Background(), st, app.RunID())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	turns := map[string]bool{}
	for i, r := range recs {
		got[fmt.Sprintf("%d %s", i/6+1, r.CallID)] = fmt.Sprintf("%s %s/%s/%s/%s", r.Tool, r.Decision, r.Policy, r.Answer, r.Outcome)
		if r.Principal != "maya" || r.At.IsZero() {
			t.Errorf("%s: principal %q at %v, want maya and a time", r.CallID, r.Principal, r.At)
		}
		if want := "maya@office"; r.Tool != "nosuch" && (r.Source != "office" || r.ActingAs != want) {
			t.Errorf("%s: source %q acting as %q, want office and %s", r.CallID, r.Source, r.ActingAs, want)
		}
		turns[r.TurnID] = true
	}
	want := map[string]string{
		"1 c1": "read allow///ok",
		"1 c2": "send ask/ask-mail/accept/ok",
		"1 c3": "send ask/ask-mail/decline/denied",
		"1 c4": "wipe deny/no-wipe//denied",
		"1 c5": "crash allow///tool_error",
		"1 c6": "nosuch allow///failed",
		"2 c1": "send ask/ask-mail/accept/ok",
	}
	if len(recs) != len(want) {
		t.Errorf("%d records for %d calls", len(recs), len(want))
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("call %s: %q, want %q", k, got[k], w)
		}
	}
	if len(turns) != 2 || turns[""] {
		t.Errorf("turn ids = %v, want two", turns)
	}
}

// The policy allowed this call and nobody was asked about it, so the record
// must not say the user declined it.
func TestAuditOfACallHeldAfterADecline(t *testing.T) {
	st := store.NewInMemoryRunStore()
	app := auditSession(t, st, offlineConfig(),
		calls(toolCall("c1", "send", `{"to":"no@x"}`), toolCall("c2", "read", `{}`)), chakratest.StubTurn{Text: "done"}, chakratest.StubTurn{Text: "done, without the read"})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	recs, err := AuditRecords(context.Background(), st, app.RunID())
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %+v, %v, want two", recs, err)
	}
	if r := recs[slices.IndexFunc(recs, func(r AuditRecord) bool { return r.CallID == "c2" })]; r.Decision != "allow" || r.Answer != "" || r.Outcome != OutcomeDenied {
		t.Errorf("record = %+v, want allowed, no answer, denied", r)
	}
}

// Tool search refuses this call before the policy sees it, and the record
// still says who the session acts for.
func TestAuditCoversACallRefusedBeforeThePolicy(t *testing.T) {
	st := store.NewInMemoryRunStore()
	cfg := offlineConfig()
	cfg.ToolSearch = &ToolSearchConfig{}
	app := auditSession(t, st, cfg, calls(toolCall("c1", "read", `{}`)), chakratest.StubTurn{Text: "done"})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	recs, err := AuditRecords(context.Background(), st, app.RunID())
	if err != nil || len(recs) != 1 {
		t.Fatalf("records = %+v, %v, want one", recs, err)
	}
	if r := recs[0]; r.Principal != "maya" || r.Decision != "" || r.Outcome != OutcomeDenied {
		t.Errorf("record = %+v, want maya, no decision, denied", r)
	}
}

// A tool's own read is a call like any other to an auditor.
func TestAuditHasTheCallsAToolMakes(t *testing.T) {
	st := store.NewInMemoryRunStore()
	app := auditSession(t, st, offlineConfig(), calls(toolCall("c1", "check", `{"to":"T1"}`)), chakratest.StubTurn{Text: "done"})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	recs, err := AuditRecords(context.Background(), st, app.RunID())
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %+v, %v, want two", recs, err)
	}
	r := recs[1]
	if r.CallID != "c1/1" || r.Tool != "peek" || r.Source != "office" || r.Principal != "maya" || r.ActingAs != "maya@office" ||
		r.Decision != DecisionAllow || r.Outcome != OutcomeOK || string(r.Args.Raw()) != `{"to":"T1"}` {
		t.Errorf("the inner read's record = %+v", r)
	}
}

func TestExportAuditWritesJSONLines(t *testing.T) {
	st := store.NewInMemoryRunStore()
	app := auditSession(t, st, offlineConfig(),
		calls(toolCall("c1", "read", `{"to":"T1"}`)), calls(toolCall("c2", "wipe", `{}`)), chakratest.StubTurn{Text: "done"})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ExportAudit(context.Background(), st, app.RunID(), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), out.String())
	}
	var rec AuditRecord
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Tool != "read" || string(rec.Args.Raw()) != `{"to":"T1"}` || rec.Principal != "maya" {
		t.Errorf("first line = %s", lines[0])
	}
	if err := ExportAudit(context.Background(), st, "nope", io.Discard); err == nil {
		t.Error("an unknown run gave no error")
	}
}

// A run stored before decisions were recorded, and one whose process died
// mid-call, still export.
func TestAuditOfARunWithNoDecisions(t *testing.T) {
	st := store.NewInMemoryRunStore()
	ctx := context.Background()
	created, err := st.CreateRun(ctx, agent.CreateRunRequest{})
	if err != nil {
		t.Fatal(err)
	}
	call := toolCall("c1", "read", `{}`)
	cut := toolCall("c2", "read", `{}`)
	if _, err := st.AppendEvents(ctx, agent.AppendEventsRequest{RunID: created.RunID, Events: []agent.Event{
		{Kind: agent.EventToolBegin, ToolCall: &call},
		{Kind: agent.EventToolEnd, ToolCall: &call, ToolResult: &core.ToolResult{}},
		{Kind: agent.EventToolBegin, ToolCall: &cut},
	}}); err != nil {
		t.Fatal(err)
	}
	recs, err := AuditRecords(ctx, st, created.RunID)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %+v, %v, want two", recs, err)
	}
	if recs[0].Outcome != OutcomeOK || recs[0].Decision != "" || recs[1].Outcome != OutcomeUnfinished {
		t.Errorf("records = %+v, want ok then unfinished, with no decision", recs)
	}
}
