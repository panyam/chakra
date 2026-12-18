package host

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
)

// turnEvents returns "kind turnID clientMessageID" for each turn event.
func (s *recordObserver) turnEvents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.evs {
		switch e.Kind {
		case HostUserInput, HostTurnDone, HostTurnFailed, HostTurnCancelled:
			out = append(out, strings.TrimSpace(string(e.Kind)+" "+e.TurnID+" "+e.ClientMessageID))
		}
	}
	return out
}

func TestTheClientMessageIDNamesTheTurn(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Submit(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-done m1" {
		t.Errorf("turn events: %s", got)
	}
}

func TestATurnWithoutAClientIDGetsOne(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "a"}, chakratest.StubTurn{Text: "b"})), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	for _, in := range []string{"one", "two"} {
		if err := app.RunTurn(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	evs := rec.turnEvents()
	if len(evs) != 4 {
		t.Fatalf("turn events: %q", evs)
	}
	first := strings.TrimPrefix(evs[0], "user-input ")
	second := strings.TrimPrefix(evs[2], "user-input ")
	if !strings.HasPrefix(first, "turn-") || evs[1] != "turn-done "+first {
		t.Errorf("first turn: %q", evs[:2])
	}
	if second == first || evs[3] != "turn-done "+second {
		t.Errorf("second turn: %q, first was %q", evs[2:], first)
	}
}

func TestASteerHasTheIDOfTheTurnItJoins(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	var app *App
	ext := pokeExt{onCall: func() {
		_, _ = app.Submit(context.Background(), "also Mean", TurnOptions{ClientMessageID: "m2"})
	}}
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(pokeCall(), chakratest.StubTurn{Text: "done"})),
		WithExtension(ext), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Submit(context.Background(), "fix Sum", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | user-input m1 m2 | turn-done m1" {
		t.Errorf("turn events: %s", got)
	}
}
