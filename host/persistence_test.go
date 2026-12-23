package host

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	gocurrent "github.com/panyam/gocurrent"
)

func newPersistedApp(t *testing.T, st agent.RunStore, stub *chakratest.StubProvider, out *strings.Builder) *App {
	t.Helper()
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), out, strings.NewReader(""), WithProvider(stub), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

func TestAppPersistsTurns(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "first answer"},
		chakratest.StubTurn{Text: "second answer"},
	)
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)

	if got := app.RunID(); got != "" {
		t.Fatalf("RunID before first turn = %q, want empty (lazy create)", got)
	}
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	runID := app.RunID()
	if runID == "" {
		t.Fatal("RunID empty after a persisted turn")
	}
	if !strings.Contains(out.String(), "session: "+runID) {
		t.Fatalf("transcript missing session line:\n%s", out.String())
	}
	if err := app.RunTurn(ctx, "two"); err != nil {
		t.Fatal(err)
	}

	resp, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun = (%+v, %v)", resp, err)
	}
	msgs := resp.Run.Messages
	if len(msgs) != 4 {
		t.Fatalf("persisted %d messages, want 4: %+v", len(msgs), msgs)
	}
	for i, want := range []string{"one", "first answer", "two", "second answer"} {
		if msgs[i].Text != want {
			t.Fatalf("persisted message %d = %q, want %q", i, msgs[i].Text, want)
		}
	}

	kinds := map[agent.EventKind]bool{}
	for _, e := range resp.Run.Events {
		kinds[e.Kind] = true
	}
	for _, want := range []agent.EventKind{agent.EventTurnBegin, agent.EventTextDelta, agent.EventTurnEnd} {
		if !kinds[want] {
			t.Fatalf("persisted event log missing %s: %+v", want, resp.Run.Events)
		}
	}
}

func TestAppResumeThreadsPersistedHistory(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	var out1 strings.Builder
	app1 := newPersistedApp(t, st, chakratest.NewStubProvider(chakratest.StubTurn{Text: "remembered"}), &out1)
	if err := app1.RunTurn(ctx, "fact"); err != nil {
		t.Fatal(err)
	}
	runID := app1.RunID()
	app1.Close()

	stub2 := chakratest.NewStubProvider(chakratest.StubTurn{Text: "recalled"})
	var out2 strings.Builder
	app2 := newPersistedApp(t, st, stub2, &out2)
	if err := app2.Resume(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if err := app2.RunTurn(ctx, "what did I say?"); err != nil {
		t.Fatal(err)
	}

	msgs := stub2.Requests()[0].Messages
	if len(msgs) != 3 || msgs[0].Text != "fact" || msgs[1].Text != "remembered" || msgs[2].Text != "what did I say?" {
		t.Fatalf("resumed model request did not thread persisted history: %+v", msgs)
	}

	resp, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if len(resp.Run.Messages) != 4 {
		t.Fatalf("resumed turn did not append to the run: %d messages, want 4", len(resp.Run.Messages))
	}
}

func TestAppResumeUnknownRunLeavesSessionIntact(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "answer"})
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	runID := app.RunID()

	if err := app.Resume(ctx, "no-such-run"); err == nil {
		t.Fatal("Resume(unknown) succeeded, want error")
	}
	if got := app.RunID(); got != runID {
		t.Fatalf("failed Resume switched the run: %q, want %q", got, runID)
	}
	if len(app.history) != 2 {
		t.Fatalf("failed Resume mutated history: %+v", app.history)
	}
}

func TestAppForkDiverges(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "shared"},
		chakratest.StubTurn{Text: "fork only"},
	)
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if err := app.RunTurn(ctx, "base"); err != nil {
		t.Fatal(err)
	}
	original := app.RunID()

	forkID, err := app.Fork(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if forkID == original || app.RunID() != forkID {
		t.Fatalf("Fork = %q (active %q), original %q", forkID, app.RunID(), original)
	}
	if err := app.RunTurn(ctx, "diverge"); err != nil {
		t.Fatal(err)
	}

	orig, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: original})
	fork, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: forkID})
	if len(orig.Run.Messages) != 2 {
		t.Fatalf("original run polluted by fork turn: %+v", orig.Run.Messages)
	}
	if len(fork.Run.Messages) != 4 || fork.Run.Messages[3].Text != "fork only" {
		t.Fatalf("fork did not accumulate the divergent turn: %+v", fork.Run.Messages)
	}
	if fork.Run.ParentID != original {
		t.Fatalf("fork ParentID = %q, want %q", fork.Run.ParentID, original)
	}
}

func TestAppForkWithoutRunErrors(t *testing.T) {
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider()
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if _, err := app.Fork(context.Background(), "", 0); err == nil {
		t.Fatal("Fork with no active run succeeded, want error")
	}
}

func TestAppAttachRunCreateOrResume(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()

	var out1 strings.Builder
	app1 := newPersistedApp(t, st, chakratest.NewStubProvider(chakratest.StubTurn{Text: "day one"}), &out1)
	if err := app1.AttachRun(ctx, "daily"); err != nil {
		t.Fatal(err)
	}
	if app1.RunID() != "daily" {
		t.Fatalf("AttachRun(new) RunID = %q", app1.RunID())
	}
	if err := app1.RunTurn(ctx, "note this"); err != nil {
		t.Fatal(err)
	}
	app1.Close()

	stub2 := chakratest.NewStubProvider(chakratest.StubTurn{Text: "day two"})
	var out2 strings.Builder
	app2 := newPersistedApp(t, st, stub2, &out2)
	if err := app2.AttachRun(ctx, "daily"); err != nil {
		t.Fatal(err)
	}
	if err := app2.RunTurn(ctx, "continue"); err != nil {
		t.Fatal(err)
	}
	msgs := stub2.Requests()[0].Messages
	if len(msgs) != 3 || msgs[0].Text != "note this" {
		t.Fatalf("AttachRun(existing) did not resume history: %+v", msgs)
	}
}

func TestAppFailedTurnPersistsNothing(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "ok"},
		chakratest.StubTurn{Err: errors.New("model down")},
	)
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "two"); err == nil {
		t.Fatal("second turn succeeded, want provider error")
	}

	resp, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: app.RunID()})
	if len(resp.Run.Messages) != 2 {
		t.Fatalf("failed turn leaked into the run: %+v", resp.Run.Messages)
	}
}

// TestAppStepLimitedTurnPersists is the store half of issue 109. A
// step-capped turn keeps its messages in the run log too, so a restarted
// session resumes with the work the turn had already done. Only ErrMaxSteps
// behaves this way. Every other failure still persists nothing
// (TestAppFailedTurnPersistsNothing).
func TestAppStepLimitedTurnPersists(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(stepLoopTurns(2)...)
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.MaxSteps = 2
	cfg.StepBudgetWithin = -1 // these count request messages; the step note is tested on its own

	var out strings.Builder
	app, err := NewApp(cfg, &out, strings.NewReader(""), WithProvider(stub), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if err := app.RunTurn(ctx, "do the thing"); !errors.Is(err, agent.ErrMaxSteps) {
		t.Fatalf("want ErrMaxSteps, got %v", err)
	}
	runID := app.RunID()
	if runID == "" {
		t.Fatal("no run after a step-capped turn")
	}
	resp, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun = (%+v, %v)", resp, err)
	}
	msgs := resp.Run.Messages
	if len(msgs) != 5 {
		t.Fatalf("persisted %d messages, want 5: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != agent.RoleUser || msgs[0].Text != "do the thing" {
		t.Fatalf("persisted log lost the user message: %+v", msgs)
	}

	// A resumed session threads them back to the model.
	stub2 := chakratest.NewStubProvider(chakratest.StubTurn{Text: "resumed"})
	var out2 strings.Builder
	app2, err := NewApp(cfg, &out2, strings.NewReader(""), WithProvider(stub2), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	if err := app2.Resume(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if err := app2.RunTurn(ctx, "continue"); err != nil {
		t.Fatal(err)
	}
	resumed := stub2.Requests()[0].Messages
	if len(resumed) != 6 || resumed[0].Text != "do the thing" || resumed[5].Text != "continue" {
		t.Fatalf("resumed request = %+v, want the step-capped turn + continue", resumed)
	}
}

func TestAppWithoutStoreSessionMethodsError(t *testing.T) {
	ts := startTestServer(t)
	var out strings.Builder
	app, err := NewApp(testConfig(ts.URL), &out, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ctx := context.Background()
	if err := app.Resume(ctx, "x"); err == nil {
		t.Fatal("Resume without store succeeded")
	}
	if err := app.AttachRun(ctx, "x"); err == nil {
		t.Fatal("AttachRun without store succeeded")
	}
	if _, err := app.Fork(ctx, "", 0); err == nil {
		t.Fatal("Fork without store succeeded")
	}
	if got := app.RunID(); got != "" {
		t.Fatalf("RunID without store = %q", got)
	}
}

func TestEventSpineFlush(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	created, err := st.CreateRun(ctx, agent.CreateRunRequest{})
	if err != nil {
		t.Fatal(err)
	}

	rec := &recordObserver{}
	s := &eventSpine{log: gocurrent.NewQueue[HostEvent](), observers: []Observer{rec}}
	s.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTurnBegin}, persist: true})
	s.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTextDelta, Step: 1, Text: "hi"}, persist: true})
	if n := len(rec.kinds()); n != 2 {
		t.Fatalf("observer saw %d events, want 2", n)
	}

	if err := s.flush(ctx, st, func() string { return created.RunID }); err != nil {
		t.Fatal(err)
	}
	resp, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: created.RunID})
	if len(resp.Run.Events) != 2 {
		t.Fatalf("flushed %d events, want 2", len(resp.Run.Events))
	}
	if err := s.flush(ctx, st, func() string { return created.RunID }); err != nil {
		t.Fatalf("empty re-flush: %v", err)
	}
	resp, _ = st.LoadRun(ctx, agent.LoadRunRequest{RunID: created.RunID})
	if len(resp.Run.Events) != 2 {
		t.Fatalf("re-flush duplicated events: %d", len(resp.Run.Events))
	}

	missing := &eventSpine{log: gocurrent.NewQueue[HostEvent]()}
	missing.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTurnBegin}, persist: true})
	if err := missing.flush(ctx, st, func() string { return "gone" }); err == nil {
		t.Fatal("flush against a missing run succeeded, want error")
	}
}

func TestAppForkAtRewindsHistory(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "first answer"},
		chakratest.StubTurn{Text: "second answer"},
		chakratest.StubTurn{Text: "divergent answer"},
	)
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	original := app.RunID()

	forkID, err := app.Fork(ctx, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(app.history) != 2 {
		t.Fatalf("Fork at 2 left history at %d messages, want rewind to 2: %+v", len(app.history), app.history)
	}
	if err := app.RunTurn(ctx, "diverge"); err != nil {
		t.Fatal(err)
	}

	req := stub.Requests()[2].Messages
	if len(req) != 3 || req[0].Text != "one" || req[1].Text != "first answer" || req[2].Text != "diverge" {
		t.Fatalf("post-rewind model request = %+v, want first turn + diverge", req)
	}

	orig, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: original})
	if len(orig.Run.Messages) != 4 {
		t.Fatalf("original run mutated by fork-at: %d messages, want 4", len(orig.Run.Messages))
	}
	fork, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: forkID})
	if len(fork.Run.Messages) != 4 || fork.Run.Messages[2].Text != "diverge" {
		t.Fatalf("fork run = %+v, want 2 copied + 2 divergent", fork.Run.Messages)
	}
	if fork.Run.ForkPoint != 2 || fork.Run.ParentID != original {
		t.Fatalf("fork lineage = (parent %q, forkPoint %d), want (%q, 2)", fork.Run.ParentID, fork.Run.ForkPoint, original)
	}
}

func TestEventSpineRedactsTurnEndMessages(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	created, err := st.CreateRun(ctx, agent.CreateRunRequest{})
	if err != nil {
		t.Fatal(err)
	}

	rec := &recordObserver{}
	s := &eventSpine{log: gocurrent.NewQueue[HostEvent](), observers: []Observer{rec}}

	result := &agent.TurnResult{
		Text:         "done",
		Steps:        2,
		FinishReason: "stop",
		Messages: []agent.Message{
			{Role: agent.RoleUser, Text: "hi"},
			{Role: agent.RoleAssistant, Text: "done"},
		},
	}
	s.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTurnBegin}, persist: true})
	s.emit(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{Kind: agent.EventTurnEnd, Result: result}, persist: true})
	if err := s.flush(ctx, st, func() string { return created.RunID }); err != nil {
		t.Fatal(err)
	}

	// live consumer saw the full event, and the caller's TurnResult was
	// not mutated
	live := rec.evs[len(rec.evs)-1].RunnerEvent
	if live.Result == nil || len(live.Result.Messages) != 2 {
		t.Fatalf("live observer did not see full messages: %+v", live.Result)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("redaction mutated the caller's TurnResult: %+v", result.Messages)
	}

	// persisted turn-end event dropped Messages but kept the rest
	run, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: created.RunID})
	var end *agent.Event
	for i := range run.Run.Events {
		if run.Run.Events[i].Kind == agent.EventTurnEnd {
			end = &run.Run.Events[i]
		}
	}
	if end == nil || end.Result == nil {
		t.Fatal("no persisted turn-end event with a result")
	}
	if len(end.Result.Messages) != 0 {
		t.Fatalf("persisted turn-end still carries Messages: %+v", end.Result.Messages)
	}
	if end.Result.Text != "done" || end.Result.Steps != 2 || end.Result.FinishReason != "stop" {
		t.Fatalf("redaction dropped non-message fields: %+v", end.Result)
	}
}

// TestAppFailedTurnPersistsItsEvents is issue 71. When a turn fails after
// running tools, its tool calls and the error are left in the event log, so
// a restarted host can still show what it did. Messages are left out
// (TestAppFailedTurnPersistsNothing), since the history rolls back.
func TestAppFailedTurnPersistsItsEvents(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "ok"},
		chakratest.StubTurn{Err: errors.New("model down")},
	)
	var out strings.Builder
	app := newPersistedApp(t, st, stub, &out)
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	before, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: app.RunID()})
	if err := app.RunTurn(ctx, "two"); err == nil {
		t.Fatal("second turn succeeded, want provider error")
	}

	after, _ := st.LoadRun(ctx, agent.LoadRunRequest{RunID: app.RunID()})
	added := after.Run.Events[len(before.Run.Events):]
	var kinds []agent.EventKind
	for _, e := range added {
		kinds = append(kinds, e.Kind)
	}
	if len(kinds) < 3 || kinds[1] != agent.EventTurnBegin || !slices.Contains(kinds, agent.EventError) {
		t.Fatalf("failed turn's events = %v, want its input, its turn-begin and the error persisted", kinds)
	}
	if r := added[0].Record; r == nil || r.Kind != recordUserInput || r.TurnID == "" {
		t.Fatalf("failed turn's first stored event = %+v, want its user-input record", added[0])
	}
	if r := added[len(added)-1].Record; r == nil || r.Kind != recordTurnFailed {
		t.Fatalf("failed turn's last stored event = %+v, want its turn-failed record", added[len(added)-1])
	}
}
