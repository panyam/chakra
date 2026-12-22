package host

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

func TestStoredMessagesHaveTheIDsTheirEventsHad(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(pokeCall(), chakratest.StubTurn{Text: "done"})
	rec := &recordObserver{}
	st := store.NewInMemoryRunStore()
	var app *App
	ext := pokeExt{onCall: func() {
		_, _ = app.Submit(context.Background(), "also check Mean", TurnOptions{ClientMessageID: "s-1"})
	}}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub),
		WithExtension(ext), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Submit(context.Background(), "fix Sum", TurnOptions{ClientMessageID: "c-1"}); err != nil {
		t.Fatal(err)
	}
	resp, err := st.LoadRun(context.Background(), agent.LoadRunRequest{RunID: app.RunID()})
	if err != nil || !resp.Found {
		t.Fatalf("LoadRun: %v found=%v", err, resp.Found)
	}
	var stored []string
	for _, m := range resp.Run.Messages {
		stored = append(stored, string(m.Role)+" "+m.ID)
	}
	want := "[user c-1 assistant c-1.1 tool c-1.2 user s-1 assistant c-1.3]"
	if fmt.Sprint(stored) != want {
		t.Fatalf("stored = %v\nwant     %s", stored, want)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	var live []string
	var done *agent.TurnResult
	for _, ev := range rec.evs {
		switch {
		case ev.Kind == HostRunnerEvent && ev.RunnerEvent.Kind == agent.EventTextDelta:
			live = append(live, ev.RunnerEvent.MessageID)
		case ev.Kind == HostTurnDone:
			done = ev.Result
		}
	}
	if fmt.Sprint(live) != "[c-1.3]" {
		t.Errorf("text deltas have ids %v, want the stored reply's c-1.3", live)
	}
	if done == nil {
		t.Fatal("no turn-done event")
	}
	var fromDone []string
	for _, m := range done.Messages {
		fromDone = append(fromDone, m.ID)
	}
	if fmt.Sprint(fromDone) != "[c-1.1 c-1.2 s-1 c-1.3]" {
		t.Errorf("turn-done messages have ids %v", fromDone)
	}
}
