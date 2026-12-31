package host

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// senders is who sent each message among evs, as "text by label".
func senders(evs []HostEvent) string {
	var out []string
	for _, ev := range evs {
		if ev.Kind == HostUserInput {
			out = append(out, ev.Message+" by "+ev.By)
		}
	}
	return strings.Join(out, ", ")
}

func TestAMessageKeepsItsSenderAfterARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(pokeCall(), chakratest.StubTurn{Text: "done"})
	var app *App
	ext := pokeExt{onCall: func() {
		_, _ = app.Submit(ctx, "check Mean too", TurnOptions{By: "phone", ClientMessageID: "m2"})
	}}
	app, err := NewApp(&Config{}, io.Discard, strings.NewReader(""), WithProvider(stub), WithExtension(ext), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	send := func(by string) {
		if _, err := app.Submit(ctx, "fix Median", TurnOptions{By: by, ClientMessageID: "m1"}); err != nil {
			t.Fatal(err)
		}
	}
	send("terminal")
	send("browser") // a resend, which runs nothing
	const want = "fix Median by terminal, check Mean too by phone"
	if got := senders(rec.evs); got != want {
		t.Fatalf("live: %s\nwant: %s", got, want)
	}
	for _, m := range stub.Requests()[1].Messages {
		if strings.Contains(m.Text, "terminal") || strings.Contains(m.Text, "phone") {
			t.Errorf("the model reads a client's label: %q", m.Text)
		}
	}
	runID := app.RunID()
	app.Close()

	again, err := NewApp(&Config{}, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	if err := again.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	if got := senders(drain(t, again.Subscribe(sub), HostTurnDone, 1)); got != want {
		t.Fatalf("after a restart: %s\nwant: %s", got, want)
	}
}

// answers are the answers among evs.
func answers(evs []HostEvent) (out []HostEvent) {
	for _, ev := range evs {
		if ev.Kind == HostElicitResolved {
			out = append(out, ev)
		}
	}
	return out
}

func TestAnAnswerSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	rec := &recordObserver{}
	var app *App
	ask := func(actx context.Context, answer core.ElicitationResult) {
		go func() {
			for ev := range app.Subscribe(actx) {
				if ev.Kind == HostElicitRequest && app.RespondToAsk(int(ev.AskID), answer, "phone") == nil {
					return
				}
			}
		}()
		_, _ = app.barrierElicit(waitForever)(actx, core.ElicitationRequest{Message: "run rm -rf build?", RequestedSchema: []byte(`{"properties":{"confirm":{"type":"boolean"}}}`)})
	}
	ext := pokeExt{onCall: func() {
		actx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		ask(actx, core.ElicitationResult{Action: "decline", Content: map[string]any{"why": "s3cret"}})
	}}
	stub := chakratest.NewStubProvider(pokeCall(), chakratest.StubTurn{Text: "done"})
	app, err := NewApp(&Config{}, io.Discard, strings.NewReader(""), WithProvider(stub), WithExtension(ext), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "clean up"); err != nil {
		t.Fatal(err)
	}
	live := answers(rec.evs)
	if len(live) != 1 || live[0].Action != "decline" || live[0].Message != "run rm -rf build?" || live[0].By != "phone" || live[0].AskID < 0 {
		t.Fatalf("live: %+v", live)
	}
	runID := app.RunID()
	app.Close()

	stored, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range stored.Run.Events {
		if e.Record != nil && strings.Contains(string(e.Record.Data.Raw()), "s3cret") {
			t.Errorf("the store has what the user typed: %s", e.Record.Data.Raw())
		}
	}
	again, err := NewApp(&Config{}, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	if err := again.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	back := answers(drain(t, again.Subscribe(sub), HostTurnDone, 1))
	if len(back) != 1 || back[0].Action != "decline" || back[0].Message != "run rm -rf build?" || back[0].By != "phone" || !back[0].Approval || back[0].AskID != -1 || back[0].Cursor != live[0].Cursor {
		t.Fatalf("after a restart: %+v\nlive: %+v", back, live)
	}
}

func TestAnApprovalWithoutConfirmReadsAsADecline(t *testing.T) {
	confirm := core.ElicitationRequest{Message: "run it?", RequestedSchema: []byte(`{"type":"object","properties":{"confirm":{"type":"boolean"}},"required":["confirm"]}`)}
	form := core.ElicitationRequest{Message: "which branch?", RequestedSchema: []byte(`{"type":"object","properties":{"branch":{"type":"string"}}}`)}
	for _, tc := range []struct {
		name string
		req  core.ElicitationRequest
		res  core.ElicitationResult
		want string
	}{
		{"yes", confirm, core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}, "accept"},
		{"no", confirm, core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": false}}, "decline"},
		{"confirm left out", confirm, core.ElicitationResult{Action: "accept"}, "decline"},
		{"cancel", confirm, core.ElicitationResult{Action: "cancel"}, "cancel"},
		{"a form with no confirm box", form, core.ElicitationResult{Action: "accept", Content: map[string]any{"branch": "main"}}, "accept"},
	} {
		wantApproval := tc.req.Message == confirm.Message
		if got, approval := decided(tc.req, tc.res); got != tc.want || approval != wantApproval {
			t.Errorf("%s: %q, approval %v, want %q, %v", tc.name, got, approval, tc.want, wantApproval)
		}
	}
	a := newAskApp()
	rec := askRecorder(a)
	no := func(context.Context, core.ElicitationRequest) (core.ElicitationResult, error) {
		return core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": false}}, nil
	}
	if res, err := a.barrierElicit(no)(context.Background(), confirm); err != nil || res.Action != "accept" {
		t.Fatalf("the caller got %+v, err %v, and needs the form as it was", res, err)
	}
	if got := answers(rec.evs); len(got) != 1 || got[0].Action != "decline" || !got[0].Approval {
		t.Errorf("announced %+v", got)
	}
}

// waitForever is a local prompt that nobody answers.
func waitForever(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}
