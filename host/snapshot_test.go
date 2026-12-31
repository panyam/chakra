package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// declaredKinds lists the constants of a kind type from the source, so a new
// kind can't be added without a sample below.
func declaredKinds(t *testing.T, file, typ string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != typ {
			return true
		}
		for _, v := range vs.Values {
			s, err := strconv.Unquote(v.(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return true
	})
	if len(out) == 0 {
		t.Fatalf("found no %s constants in %s", typ, file)
	}
	return out
}

func assertSurvivesJSON(t *testing.T, ev HostEvent) {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got HostEvent
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, ev) {
		t.Errorf("decoded event differs\n got %+v\nwant %+v", got, ev)
	}
	render := func(ev HostEvent) string {
		var out bytes.Buffer
		NewTerminalRendererColor(&out, false).On(ev)
		return out.String()
	}
	if a, b := render(ev), render(got); a != b {
		t.Errorf("rendered %q in process, and %q after JSON", a, b)
	}
}

func TestEveryHostEventSurvivesJSON(t *testing.T) {
	started := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	call := &agent.ToolCall{ID: "c1", Name: "echo", Args: core.NewRawJSON([]byte(`{"message":"hi"}`))}
	samples := []HostEvent{
		{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventToolBegin, Step: 1, ToolCall: call}, ToolSource: "srv"},
		{Kind: HostCommandResult, Command: CmdResult{Kind: CmdMessage, Message: "ok"}},
		{Kind: HostTurnDone, TurnID: "t1", Result: &agent.TurnResult{Text: "done", Messages: []agent.Message{{Role: agent.RoleAssistant, Text: "done"}}, Steps: 1}},
		{Kind: HostTurnFailed, TurnID: "t1", Err: "boom"},
		{Kind: HostTurnCancelled, TurnID: "t1", Err: "running echo"},
		{Kind: HostSessionChanged, RunID: "r1"},
		{Kind: HostSessionWarn, Err: "store is slow"},
		{Kind: HostTriggerFired, TurnID: "t2", Label: "on-push"},
		{Kind: HostSkillsLoaded, ServerID: "srv", Loaded: 2, Skipped: 1},
		{Kind: HostSkillSkipped, ServerID: "srv", URI: "skill://a", Err: "too big"},
		{Kind: HostEventDropped, ServerID: "srv", EventName: "push"},
		{Kind: HostTaskStatus, TaskStatus: &core.DetailedTask{ResultType: core.ResultTypeComplete, TaskInfoV2: core.TaskInfoV2{TaskID: "k1", Status: core.TaskCancelled}}},
		{Kind: HostTaskDetached, Task: &TaskSnapshot{TaskID: "k1", Tool: "build", StartedAt: started, Status: core.TaskWorking}},
		{Kind: HostTaskCompleted, Task: &TaskSnapshot{TaskID: "k1", Tool: "build", StartedAt: started, Status: core.TaskCompleted, Result: "42 pages"}},
		{Kind: HostMessage, Message: "hello"},
		{Kind: HostSubAgentEvent, SubAgent: agent.SubAgentEvent{Scope: "researcher", Depth: 1, Event: agent.Event{Kind: agent.EventToolBegin, ToolCall: call}}},
		{Kind: HostServerStateChanged, ServerID: "srv", ServerState: "failed", Err: "refused"},
		{Kind: HostHandoff, From: "a", To: "b"},
		{Kind: HostElicitRequest, AskID: 3, Elicit: &core.ElicitationRequest{Message: "run it?"}},
		{Kind: HostElicitResolved, AskID: 3, By: "phone", Action: "accept", Approval: true, Message: "run it?"},
		{Kind: HostUserInput, TurnID: "t1", Message: "hi", ClientMessageID: "m1", Cursor: "c", TurnStart: "s"},
		{Kind: HostProcessOutput, ProcessOutput: &ProcessOutput{Source: "exec", ID: "p1", Text: "line\n", Exited: true, ExitCode: 2}},
		{Kind: HostSessionMessage, SessionMessage: &SessionMessage{ID: "smsg-1", From: SessionRef{ID: "s1", Title: "Fix the library", Product: "coding"}, Text: "it's in", Event: "fix.merged", Data: core.NewRawJSON([]byte(`{"pr":7}`)), Time: time.Unix(1700000000, 0).UTC(), Handled: true}},
		{Kind: HostSessionUpdated, Message: "model: claude", By: "phone", ClientMessageID: "m2", Settings: &SessionSettings{ModelLabel: "claude", ActiveProvider: "claude", ApprovalMode: "ask"}},
		{Kind: HostRecord, Record: &agent.Record{Kind: "receipt", Data: core.NewRawJSON([]byte(`{"n":1}`))}},
	}
	seen := map[string]bool{}
	for _, ev := range samples {
		seen[string(ev.Kind)] = true
		t.Run(string(ev.Kind), func(t *testing.T) { assertSurvivesJSON(t, ev) })
	}
	for _, k := range declaredKinds(t, "hostevent.go", "HostEventKind") {
		if !seen[k] {
			t.Errorf("HostEventKind %q has no sample here, so nothing checks that it survives JSON", k)
		}
	}
}

func TestEveryCommandResultSurvivesJSON(t *testing.T) {
	tool := core.ToolDef{Name: "echo", Description: "says it back"}
	samples := []CmdResult{
		{Kind: CmdMessage, Message: "ok"},
		{Kind: CmdProviders, Providers: []string{"a", "b"}, ActiveProvider: "b"},
		{Kind: CmdSession, RunID: "r1"},
		{Kind: CmdSessions, RunID: "r1", Sessions: []agent.RunInfo{{ID: "r1", MessageCount: 4, ParentID: "r0", ForkPoint: 2}}, SessionsNote: "1 shown"},
		{Kind: CmdTools, Tools: []core.ToolDef{tool}},
		{Kind: CmdHistory, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}},
		{Kind: CmdHealth, Health: &provider.ProviderHealth{Active: "backup", ConsecutiveFailures: 2, LastError: "503"}},
		{Kind: CmdTasks, Tasks: []TaskSnapshot{{TaskID: "k1", Tool: "build", StartedAt: time.Now().UTC().Round(0), Status: core.TaskWorking}}},
		{Kind: CmdApproval, Approval: &ApprovalStatus{Mode: "read-only-auto"}, Message: "approval mode: read-only-auto"},
		{Kind: CmdServers, Servers: []ServerStatus{
			{MemberStatus: client.MemberStatus{ID: "up", State: client.StateReady, Required: true}},
			{MemberStatus: client.MemberStatus{ID: "down", State: client.StateFailed, Err: errors.New("connection refused")}},
			{MemberStatus: client.MemberStatus{ID: "auth", State: client.StateNeedsLogin}, CanLogin: true},
		}},
		{Kind: CmdServerTools, ServerID: "srv", Tools: []core.ToolDef{tool}},
		{Kind: CmdQuit, Quit: true},
	}
	seen := map[string]bool{}
	for _, res := range samples {
		seen[string(res.Kind)] = true
		t.Run(string(res.Kind), func(t *testing.T) {
			assertSurvivesJSON(t, HostEvent{Kind: HostCommandResult, Command: res})
		})
	}
	for _, k := range declaredKinds(t, "commands.go", "CmdKind") {
		if !seen[k] {
			t.Errorf("CmdKind %q has no sample here, so nothing checks that it survives JSON", k)
		}
	}
}

func TestTaskCompletedLines(t *testing.T) {
	for _, tc := range []struct {
		name string
		task TaskSnapshot
		want string
	}{
		{"completed", TaskSnapshot{Status: core.TaskCompleted, Result: "42 pages"}, "completed: 42 pages"},
		{"failed", TaskSnapshot{Status: core.TaskFailed, Error: "disk full"}, "failed: disk full"},
		{"lost", TaskSnapshot{Status: core.TaskWorking, Error: "server went away"}, "ended: server went away"},
		{"cancelled", TaskSnapshot{Status: core.TaskCancelled}, "cancelled"},
	} {
		tc.task.TaskID, tc.task.Tool = "k1", "build"
		var out bytes.Buffer
		NewTerminalRendererColor(&out, false).On(HostEvent{Kind: HostTaskCompleted, Task: &tc.task})
		if want := "· task k1 (build) " + tc.want + "\n"; out.String() != want {
			t.Errorf("%s: %q, want %q", tc.name, out.String(), want)
		}
	}
}

func TestCutTextKeepsWholeRunes(t *testing.T) {
	if got := cutText("short", 10); got != "short" {
		t.Errorf("cutText under the cap = %q", got)
	}
	got := cutText(strings.Repeat("é", 10), 5)
	if got != "éé…" || !utf8.ValidString(got) {
		t.Errorf("cutText = %q, want two whole runes and an ellipsis", got)
	}
}
