package wire

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/proto"
)

// The fields each kind sets, besides Kind. A kind missing here, or a Go field
// that no kind lists, fails a test below.
var (
	frameFields = []string{"RunID", "Cursor", "TurnStart"} // on every kind

	hostFields = map[host.HostEventKind][]string{
		host.HostRunnerEvent:        {"RunnerEvent", "ToolSource"},
		host.HostSubAgentEvent:      {"SubAgent", "ToolSource"},
		host.HostUserInput:          {"TurnID", "Message", "Label", "ClientMessageID", "By"},
		host.HostTurnDone:           {"TurnID", "Result"},
		host.HostTurnFailed:         {"TurnID", "Err"},
		host.HostTurnCancelled:      {"TurnID", "Err"},
		host.HostCommandResult:      {"Command"},
		host.HostSessionChanged:     {},
		host.HostSessionWarn:        {"Err"},
		host.HostTriggerFired:       {"TurnID", "Label"},
		host.HostMessage:            {"Message"},
		host.HostElicitRequest:      {"AskID", "Elicit"},
		host.HostElicitResolved:     {"AskID", "By", "Action", "Approval", "Message"},
		host.HostSkillsLoaded:       {"ServerID", "Loaded", "Skipped"},
		host.HostSkillSkipped:       {"ServerID", "URI", "Err"},
		host.HostEventDropped:       {"ServerID", "EventName"},
		host.HostTaskStatus:         {"TaskStatus"},
		host.HostTaskDetached:       {"Task"},
		host.HostTaskCompleted:      {"Task"},
		host.HostServerStateChanged: {"ServerID", "ServerState", "Err"},
		host.HostHandoff:            {"From", "To"},
		host.HostProcessOutput:      {"ProcessOutput"},
		host.HostRecord:             {"TurnID", "Record"},
		host.HostSessionMessage:     {"SessionMessage"},
		host.HostSessionUpdated:     {"Message", "By", "ClientMessageID", "Settings"},
	}

	runnerFields = map[agent.EventKind][]string{
		agent.EventTurnBegin:       {},
		agent.EventThinkingBegin:   {},
		agent.EventThinkingDelta:   {"Text"},
		agent.EventThinkingEnd:     {},
		agent.EventTextDelta:       {"Text"},
		agent.EventTextWithdrawn:   {"Reason", "Text"},
		agent.EventToolBegin:       {"ToolCall"},
		agent.EventToolEnd:         {"ToolCall", "ToolResult"},
		agent.EventToolError:       {"ToolCall", "Error"},
		agent.EventToolDenied:      {"ToolCall", "Reason"},
		agent.EventToolCancelled:   {"ToolCall", "Reason"},
		agent.EventToolUnavailable: {"ToolCall", "Reason"},
		agent.EventCompaction:      {"Compaction"},
		agent.EventSignal:          {"Signal"},
		agent.EventTurnContinued:   {"Reason"},
		agent.EventStuck:           {"Stuck"},
		agent.EventRetrieved:       {"Retrieval"},
		agent.EventRefusalFree:     {"Reason"},
		agent.EventPlan:            {"Plan"},
		agent.EventSlot:            {"Slot"},
		agent.EventStep:            {"Model", "Usage"},
		agent.EventTurnEnd:         {"Result"},
		agent.EventError:           {"Error"},
		agent.EventRecord:          {"Record"},
	}

	commandFields = map[host.CmdKind][]string{
		host.CmdMessage:     {},
		host.CmdProviders:   {"Providers", "ActiveProvider"},
		host.CmdSession:     {"RunID"},
		host.CmdSessions:    {"Sessions", "RunID", "SessionsNote"},
		host.CmdTools:       {"Tools"},
		host.CmdHistory:     {"Messages"},
		host.CmdHealth:      {"Health"},
		host.CmdTasks:       {"Tasks"},
		host.CmdApproval:    {"Approval"},
		host.CmdServers:     {"Servers"},
		host.CmdServerTools: {"ServerID", "Tools"},
		host.CmdQuit:        {},
	}
)

func TestEveryHostEventFieldSurvives(t *testing.T) {
	covers(t, hostFields, "../../../host/hostevent.go", "HostEventKind", reflect.TypeFor[host.HostEvent](), append(frameFields, "Kind"))
	for kind, fields := range hostFields {
		ev := host.HostEvent{Kind: kind}
		fillFields(t, &ev, append(fields, frameFields...))
		t.Run(string(kind), func(t *testing.T) { sameEvent(t, ev) })
	}
}

func TestEveryRunnerEventFieldSurvives(t *testing.T) {
	covers(t, runnerFields, "../../../events.go", "EventKind", reflect.TypeFor[agent.Event](), []string{"Kind", "Step", "MessageID"})
	for kind, fields := range runnerFields {
		e := agent.Event{Kind: kind}
		fillFields(t, &e, append(fields, "Step", "MessageID"))
		t.Run(string(kind), func(t *testing.T) {
			sameEvent(t, host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: e})
			sameEvent(t, host.HostEvent{Kind: host.HostSubAgentEvent, SubAgent: agent.SubAgentEvent{Scope: "a/b", Depth: 2, Event: e}})
		})
	}
}

func TestEveryCommandFieldSurvives(t *testing.T) {
	covers(t, commandFields, "../../../host/commands.go", "CmdKind", reflect.TypeFor[host.CmdResult](), []string{"Kind", "Message", "Quit", "Changed"})
	for kind, fields := range commandFields {
		r := host.CmdResult{Kind: kind}
		fillFields(t, &r, append(fields, "Message", "Quit", "Changed"))
		t.Run(string(kind), func(t *testing.T) {
			got := CommandFromProto(resend(t, CommandToProto(r)))
			if g, w := canonical(t, got), canonical(t, r); !reflect.DeepEqual(g, w) {
				t.Errorf("got  %v\nwant %v", g, w)
			}
		})
	}
}

// A value JSON would write as null, or an event with nothing in its field,
// must not panic on either side.
func TestEmptyEventsSurvive(t *testing.T) {
	for kind := range hostFields {
		sameEvent(t, host.HostEvent{Kind: kind})
	}
	for kind := range runnerFields {
		EventFromProto(EventToProto(host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: agent.Event{Kind: kind}}))
	}
	for kind := range commandFields {
		CommandFromProto(CommandToProto(host.CmdResult{Kind: kind}))
	}
}

func TestAnUnknownKindKeepsItsPlace(t *testing.T) {
	want := host.HostEvent{Kind: "from-the-future", RunID: "r1", Cursor: "r1.7", TurnStart: "r1.2"}
	if got := EventFromProto(resend(t, EventToProto(want))); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestEveryServerStateSurvives(t *testing.T) {
	for s := client.StateDisabled; s.String() != "unknown"; s++ {
		if got := connState(s.String()); got != s {
			t.Errorf("%s came back as %s", s, got)
		}
	}
	if got := connState("from-the-future"); got.String() != "unknown" {
		t.Errorf("a new state came back as %s", got)
	}
}

// A process can print any bytes, and a token can end inside a character.
func TestBrokenUTF8IsRepaired(t *testing.T) {
	bad := "ok\xff"
	for name, ev := range map[string]host.HostEvent{
		"process": {Kind: host.HostProcessOutput, ProcessOutput: &host.ProcessOutput{Text: bad}},
		"nested": {Kind: host.HostTurnDone, Result: &agent.TurnResult{
			Messages: []agent.Message{{Text: bad}}, Logprobs: []agent.TokenLogprob{{Token: bad}}, UsageByModel: map[string]agent.Usage{bad: {InputTokens: 3}},
		}},
		"structured": {Kind: host.HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventToolEnd, ToolResult: &core.ToolResult{StructuredContent: map[string]any{"out": bad}}}},
		"labels":     {Kind: host.HostCommandResult, Command: host.CmdResult{Kind: host.CmdSessions, Sessions: []agent.RunInfo{{Labels: map[string]string{"title": bad}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := EventFromProto(resend(t, EventToProto(ev)))
			b, _ := json.Marshal(got)
			if !strings.Contains(string(b), "ok\uFFFD") {
				t.Errorf("got %s", b)
			}
		})
	}
}

// Models write arguments that aren't JSON. The event JSON couldn't hold them.
func TestBrokenArgumentsSurvive(t *testing.T) {
	args := `{"path": "a.go`
	ev := host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{ID: "c1", Name: "read", Args: core.NewRawJSON([]byte(args))}}}
	if got := EventFromProto(resend(t, EventToProto(ev))).RunnerEvent.ToolCall; got == nil || string(got.Args.Raw()) != args {
		t.Errorf("got %+v", got)
	}
}

func TestStructuredContentCanBeAnyJSON(t *testing.T) {
	for _, v := range []any{map[string]any{"n": 1.5}, []any{"a", 2.0}, "text", 3.0, true} {
		if got := ToolResultFromProto(ToolResultToProto(core.ToolResult{StructuredContent: v})); !reflect.DeepEqual(got.StructuredContent, v) {
			t.Errorf("%v came back as %v", v, got.StructuredContent)
		}
	}
}

func sameEvent(t *testing.T, ev host.HostEvent) {
	t.Helper()
	got := EventFromProto(resend(t, EventToProto(ev)))
	if d := Diff(got, ev); d != "" {
		t.Error(d)
	}
}

// resend sends m over the wire.
func resend[M proto.Message](t *testing.T, m M) M {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	out := m.ProtoReflect().New().Interface().(M)
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func canonical(t *testing.T, v any) any {
	t.Helper()
	c, err := Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// covers fails for a kind in the source with no entry in fields, and for a
// field of typ that neither an entry nor common lists.
func covers[K ~string](t *testing.T, fields map[K][]string, file, kindType string, typ reflect.Type, common []string) {
	t.Helper()
	for _, k := range declaredKinds(t, file, kindType) {
		if _, ok := fields[K(k)]; !ok {
			t.Errorf("%s %q has no entry in this test", kindType, k)
		}
	}
	used := slices.Clone(common)
	for _, f := range fields {
		used = append(used, f...)
	}
	for f := range typ.Fields() {
		if f.IsExported() && !slices.Contains(used, f.Name) {
			t.Errorf("no kind sets %s.%s, so nothing checks that a client gets it", typ, f.Name)
		}
	}
}

func declaredKinds(t *testing.T, file, typ string) (out []string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == typ {
				for _, v := range vs.Values {
					s, err := strconv.Unquote(v.(*ast.BasicLit).Value)
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, s)
				}
			}
		}
		return true
	})
	if len(out) == 0 {
		t.Fatalf("found no %s in %s", typ, file)
	}
	return out
}

func fillFields(t *testing.T, ptr any, fields []string) {
	t.Helper()
	v := reflect.ValueOf(ptr).Elem()
	n := 0
	for _, name := range fields {
		f := v.FieldByName(name)
		if !f.IsValid() {
			t.Fatalf("%s has no field %s", v.Type(), name)
		}
		fill(t, f, &n)
	}
	// The host sets both to the record's turn, to "steer" on a user input
	// that joined a turn, and to one of three actions on an answer.
	if ev, ok := ptr.(*host.HostEvent); ok {
		if ev.Record != nil {
			ev.TurnID = ev.Record.TurnID
		}
		if ev.Kind == host.HostUserInput {
			ev.Label = steerLabel
		}
		if ev.Action != "" {
			ev.Action = "decline"
		}
	}
}

// fill gives v and everything in it a value of its own, so a field that is
// lost or swapped shows.
func fill(t *testing.T, v reflect.Value, n *int) {
	t.Helper()
	*n++
	raw := json.RawMessage(`{"n":` + strconv.Itoa(*n) + `}`)
	switch v.Interface().(type) {
	case time.Time:
		v.Set(reflect.ValueOf(time.Date(2026, 12, 28, 9, 0, *n, 7, time.UTC)))
		return
	case core.RawJSON:
		v.Set(reflect.ValueOf(core.NewRawJSON(raw)))
		return
	case json.RawMessage:
		v.Set(reflect.ValueOf(raw))
		return
	case client.ConnState:
		v.Set(reflect.ValueOf(client.StateFailed))
		return
	case agent.Event:
		v.Set(reflect.ValueOf(agent.Event{Kind: agent.EventTextDelta, Text: "t"}))
		return
	case host.CmdResult:
		v.Set(reflect.ValueOf(host.CmdResult{Kind: host.CmdMessage, Message: "m"}))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString("s" + strconv.Itoa(*n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(int64(*n))
	case reflect.Float64:
		v.SetFloat(float64(*n) + 0.5)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), n)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		fill(t, v.Index(0), n)
		fill(t, v.Index(1), n)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(t, k, n)
		fill(t, e, n)
		v.SetMapIndex(k, e)
	case reflect.Interface:
		if v.Type() == reflect.TypeFor[error]() {
			v.Set(reflect.ValueOf(errors.New("e" + strconv.Itoa(*n))))
			return
		}
		v.Set(reflect.ValueOf(map[string]any{"any": float64(*n)}))
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() && f.Type.Kind() != reflect.Func {
				fill(t, v.Field(i), n)
			}
		}
	default:
		t.Fatalf("can't fill a %s", v.Type())
	}
}
