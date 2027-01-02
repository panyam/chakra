package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

func storedKinds(t *testing.T, st agent.RunStore, runID string) []string {
	t.Helper()
	resp, err := st.LoadRun(context.Background(), agent.LoadRunRequest{RunID: runID})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun(%q) = %+v, %v", runID, resp, err)
	}
	out := make([]string, len(resp.Run.Events))
	for i, e := range resp.Run.Events {
		out[i] = string(e.Kind)
		if e.Record != nil {
			out[i] = e.Record.Kind
		}
	}
	return out
}

// A server records a receipt between two turns. A live subscriber gets it
// in order, LoadRun returns it between the turns, and a replay after a
// restart delivers it at the same position with the same cursor.
func TestRecord_BetweenTurnsIsLiveAndReplaysAtTheSamePosition(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "t1"}, chakratest.StubTurn{Text: "t2"})
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	if err := first.RunTurn(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	data := core.NewRawJSON(json.RawMessage(`{"id":"m2"}`))
	cur, err := first.Record(ctx, agent.Record{Kind: "app.receipt", Data: data, TurnID: "m2"})
	if err != nil || cur == "" {
		t.Fatalf("Record = %q, %v", cur, err)
	}
	if err := first.RunTurn(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	runID := first.RunID()
	first.Close()

	rec.mu.Lock()
	live := slices.Clone(rec.evs)
	rec.mu.Unlock()
	var at int
	for i, ev := range live {
		if ev.Kind == HostRecord {
			at = i
		}
	}
	if at == 0 || live[at].Cursor != cur || live[at].Record.Kind != "app.receipt" || live[at].TurnID != "m2" {
		t.Fatalf("live record = %+v, want app.receipt for m2 at cursor %s", live[at], cur)
	}
	if live[at-1].Kind != HostTurnDone || live[at+1].Kind != HostUserInput {
		t.Fatalf("live record sits between %s and %s, want between the turns", live[at-1].Kind, live[at+1].Kind)
	}

	kinds := storedKinds(t, st, runID)
	i := slices.Index(kinds, "app.receipt")
	if i < 1 || kinds[i-1] != recordTurnDone || kinds[i+1] != recordUserInput {
		t.Fatalf("stored events = %v, want app.receipt between the turns", kinds)
	}

	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if err := second.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var got *HostEvent
	for _, ev := range drain(t, second.Subscribe(subCtx), HostTurnDone, 2) {
		if ev.Kind == HostRecord {
			got = &ev
		}
	}
	if got == nil || got.Cursor != cur || got.TurnID != "m2" || got.Record.Kind != "app.receipt" || string(got.Record.Data.Raw()) != `{"id":"m2"}` {
		t.Fatalf("replayed record = %+v, want app.receipt for m2 at cursor %s", got, cur)
	}
}

// A record written while a turn waits on the model joins the log between
// the turn's events, in the order it happened.
func TestRecord_DuringATurnKeepsItsPlace(t *testing.T) {
	ctx := context.Background()
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	prov := gatedProvider{chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}), make(chan struct{})}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(prov), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	done := make(chan error, 1)
	go func() { done <- app.RunTurn(ctx, "hello") }()
	deadline := time.Now().Add(2 * time.Second)
	for !rec.has(HostRunnerEvent) {
		if time.Now().After(deadline) {
			t.Fatal("the turn never began")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := app.Record(ctx, agent.Record{Kind: "app.note"}); err != nil {
		t.Fatal(err)
	}
	close(prov.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	kinds := storedKinds(t, st, app.RunID())
	i := slices.Index(kinds, "app.note")
	if i < 0 || i < slices.Index(kinds, string(agent.EventTurnBegin)) || i > slices.Index(kinds, string(agent.EventTextDelta)) {
		t.Fatalf("stored events = %v, want app.note after turn-begin and before the reply", kinds)
	}
}

func TestRecord_RejectsReservedKinds(t *testing.T) {
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(store.NewInMemoryRunStore()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	for _, kind := range []string{"", "chakra.user-input", "chakra.mine"} {
		if _, err := app.Record(context.Background(), agent.Record{Kind: kind}); !errors.Is(err, ErrReservedRecordKind) {
			t.Fatalf("Record(%q) error = %v, want ErrReservedRecordKind", kind, err)
		}
	}
}

// recorderExt writes one record from its tool, mid-turn.
type recorderExt struct {
	BaseExtension
	record func(context.Context, agent.Record) (string, error)
	err    error
	runs   []agent.Run
}

func (e *recorderExt) Name() string { return "recorder" }
func (e *recorderExt) SetRecord(record func(context.Context, agent.Record) (string, error)) {
	e.record = record
}
func (e *recorderExt) RestoreRun(run agent.Run) { e.runs = append(e.runs, run) }
func (e *recorderExt) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	return src, src.AddToolFunc(core.ToolDef{Name: "note", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, _ map[string]any) (*core.ToolResult, error) {
			_, e.err = e.record(ctx, agent.Record{Kind: "app.note", Data: core.NewRawJSON([]byte(`{"n":1}`))})
			return &core.ToolResult{}, nil
		})
}

func TestAnExtensionWritesARecordAndGetsItBackAfterARestart(t *testing.T) {
	ctx, st := context.Background(), store.NewInMemoryRunStore()
	build := func(ext Extension, turns ...chakratest.StubTurn) *App {
		app, err := NewApp(&Config{Model: ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""),
			WithProvider(chakratest.NewStubProvider(turns...)), WithRunStore(st), WithExtension(ext))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		if err := app.AttachRun(ctx, "s1"); err != nil {
			t.Fatal(err)
		}
		return app
	}
	first := &recorderExt{}
	app := build(first, chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "note", Args: core.NewRawJSON([]byte(`{}`))}}}, chakratest.StubTurn{Text: "noted"})
	if err := app.RunTurn(ctx, "note it"); err != nil || first.err != nil {
		t.Fatalf("turn: %v, record: %v", err, first.err)
	}
	if kinds := storedKinds(t, st, "s1"); !slices.Contains(kinds, "app.note") {
		t.Fatalf("stored = %q, want app.note among them", kinds)
	}

	second := &recorderExt{}
	build(second)
	if len(second.runs) != 1 || !slices.ContainsFunc(second.runs[0].Events, func(e agent.Event) bool { return e.Record != nil && e.Record.Kind == "app.note" }) {
		t.Errorf("RestoreRun got %+v, want the record", second.runs)
	}
}
