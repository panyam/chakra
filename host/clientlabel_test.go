package host

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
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
