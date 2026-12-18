package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

func TestASecondSubmitWithTheSameIDRunsNoTurn(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "again"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	for i := range 2 {
		if steered, err := app.Submit(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); steered || err != nil {
			t.Fatalf("Submit %d: steered %v, err %v", i+1, steered, err)
		}
	}
	if n := len(stub.Requests()); n != 1 {
		t.Errorf("%d model calls, want 1", n)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-done m1" {
		t.Errorf("turn events: %s", got)
	}
}

func TestAResendWhileTheTurnRunsWaitsForIt(t *testing.T) {
	ts := startTestServer(t)
	rec := &recordObserver{}
	ext := newWaitExt()
	stub := chakratest.NewStubProvider(waitCall(), chakratest.StubTurn{Text: "done"}, chakratest.StubTurn{Text: "extra"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithExtension(ext), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	first := submitAsync(app, "job", "m1")
	waitStarted(t, ext)
	resend := submitAsync(app, "job", "m1")
	select {
	case err := <-resend:
		t.Fatalf("the resend returned %v before the turn ended", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(ext.release)
	if err := turnErr(t, first); err != nil {
		t.Fatal(err)
	}
	if err := turnErr(t, resend); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if n := len(stub.Requests()); n != 2 {
		t.Errorf("%d model calls, want 2: the resend must not steer or start a turn", n)
	}
	if got := strings.Join(rec.turnEvents(), " | "); got != "user-input m1 m1 | turn-done m1" {
		t.Errorf("turn events: %s", got)
	}
}

func TestTheSameIDWithOtherInputIsRefused(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "unused"})
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if _, err := app.Submit(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Submit(context.Background(), "goodbye", TurnOptions{ClientMessageID: "m1"}); !errors.Is(err, ErrClientMessageIDReused) {
		t.Fatalf("Submit with m1 and other input: %v, want ErrClientMessageIDReused", err)
	}
	if n := len(stub.Requests()); n != 1 {
		t.Errorf("%d model calls, want 1", n)
	}
}

func TestAResendOfACancelledTurnIsCancelledToo(t *testing.T) {
	ts := startTestServer(t)
	ext := newWaitExt()
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(waitCall(), chakratest.StubTurn{Text: "unused"})), WithExtension(ext))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	done := submitAsync(app, "slow", "m1")
	waitStarted(t, ext)
	app.CancelTurn("m1")
	if err := turnErr(t, done); !errors.Is(err, ErrTurnCancelled) {
		t.Fatal(err)
	}
	if _, err := app.Submit(context.Background(), "slow", TurnOptions{ClientMessageID: "m1"}); !errors.Is(err, ErrTurnCancelled) {
		t.Errorf("resend: %v, want ErrTurnCancelled", err)
	}
}

func TestTheSentIDsSurviveAResume(t *testing.T) {
	ts := startTestServer(t)
	st := store.NewInMemoryRunStore()
	ext := newWaitExt()
	first, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, waitCall(), chakratest.StubTurn{Text: "unused"})),
		WithExtension(ext), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Submit(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	done := submitAsync(first, "slow", "m2")
	waitStarted(t, ext)
	first.CancelTurn("m2")
	if err := turnErr(t, done); !errors.Is(err, ErrTurnCancelled) {
		t.Fatal(err)
	}
	runID := first.RunID()
	first.Close()

	rec := &recordObserver{}
	stub := chakratest.NewStubProvider()
	second, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(stub), WithRunStore(st), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.Resume(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Submit(context.Background(), "hello", TurnOptions{ClientMessageID: "m1"}); err != nil {
		t.Errorf("resend of m1 after resume: %v", err)
	}
	if _, err := second.Submit(context.Background(), "slow", TurnOptions{ClientMessageID: "m2"}); !errors.Is(err, ErrTurnCancelled) {
		t.Errorf("resend of m2 after resume: %v, want ErrTurnCancelled", err)
	}
	if _, err := second.Submit(context.Background(), "other", TurnOptions{ClientMessageID: "m1"}); !errors.Is(err, ErrClientMessageIDReused) {
		t.Errorf("m1 with other input after resume: %v", err)
	}
	if n := len(stub.Requests()); n != 0 || rec.has(HostUserInput) {
		t.Errorf("%d model calls and events %v after resume, want none", n, rec.kinds())
	}
}

func TestASessionRemembersItsLastSixteenIDs(t *testing.T) {
	var s sentMessages
	for i := range keepSent + 1 {
		m, first, err := s.claim(string(rune('a'+i)), "h")
		if err != nil || !first {
			t.Fatal(first, err)
		}
		s.finish(m, false, nil)
	}
	if _, first, _ := s.claim("a", "h"); !first {
		t.Error("the oldest id is still remembered past the limit")
	}
	if _, first, _ := s.claim("q", "h"); first {
		t.Error("the newest id was forgotten")
	}
}
