package host

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra/store"
)

func (s *recordObserver) updates() []HostEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []HostEvent
	for _, e := range s.evs {
		if e.Kind == HostSessionUpdated {
			out = append(out, e)
		}
	}
	return out
}

func newSettingsApp(t *testing.T) (*App, *recordObserver) {
	t.Helper()
	cfg := &Config{Connections: twoConn(), Approval: &ApprovalConfig{Mode: "ask"}}
	rec := &recordObserver{}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProviderBuilder(stubBuilder(t)),
		WithRunStore(store.NewInMemoryRunStore()), WithRoots(t.TempDir()), WithObserver(rec))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.AttachRun(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	return app, rec
}

func TestACommandThatChangesTheSessionTellsEveryone(t *testing.T) {
	app, rec := newSettingsApp(t)
	dir := t.TempDir()
	for i, tc := range []struct{ line, says string }{
		{"/provider cloud", "model: cloud"},
		{"/approve allow", "approval mode: allow"},
		{"/fork b", "session: b"},
		{"/resume a", "session: a"},
		{"/add-dir " + dir, "added folder "},
	} {
		if _, err := app.DispatchWith(context.Background(), tc.line, DispatchOptions{By: "phone", ClientMessageID: tc.line}); err != nil {
			t.Fatalf("%s: %v", tc.line, err)
		}
		got := rec.updates()
		if len(got) != i+1 {
			t.Fatalf("%s: %d updates so far, want %d", tc.line, len(got), i+1)
		}
		ev := got[i]
		if !strings.HasPrefix(ev.Message, tc.says) || ev.By != "phone" || ev.ClientMessageID != tc.line {
			t.Errorf("%s announced %+v", tc.line, ev)
		}
		if ev.Settings == nil || *ev.Settings != app.Settings() || ev.RunID != app.RunID() {
			t.Errorf("%s announced %+v on run %q, and the session has %+v on %q", tc.line, ev.Settings, ev.RunID, app.Settings(), app.RunID())
		}
	}
	if s := app.Settings(); s.ActiveProvider != "cloud" || s.ApprovalMode != "allow" {
		t.Errorf("settings = %+v", s)
	}
}

func TestACommandThatChangesNothingIsPrivate(t *testing.T) {
	app, rec := newSettingsApp(t)
	for _, line := range []string{"/provider", "/provider local", "/provider nope", "/approve", "/approve ask", "/session", "/sessions", "/resume nope", "/add-dir /no/such/dir", "/tools", "/bogus"} {
		_, _ = app.Dispatch(context.Background(), line)
		if got := rec.updates(); len(got) != 0 {
			t.Fatalf("%s announced %+v", line, got)
		}
	}
}

func TestAGoCallerAnnouncesItsChangeToo(t *testing.T) {
	app, rec := newSettingsApp(t)
	ctx := context.Background()
	if err := app.SwitchProvider("cloud"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Fork(ctx, "b", 0); err != nil {
		t.Fatal(err)
	}
	if err := app.Resume(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if got := rec.updates(); len(got) != 3 {
		t.Fatalf("got %d updates, want 3: %+v", len(got), got)
	}
}

// Two clients switch at once. The last event a client reads has to agree with
// the session, or its status line is wrong until the next change.
func TestTheLastUpdateHasTheSettingsThatHold(t *testing.T) {
	app, rec := newSettingsApp(t)
	var wg sync.WaitGroup
	for _, name := range []string{"cloud", "local"} {
		wg.Go(func() {
			for range 50 {
				_, _ = app.Dispatch(context.Background(), "/provider "+name)
			}
		})
	}
	wg.Wait()
	got := rec.updates()
	if len(got) == 0 || *got[len(got)-1].Settings != app.Settings() {
		t.Fatalf("the last of %d updates differs from %+v", len(got), app.Settings())
	}
}

// The connection on the status line has to be the one that answers.
func TestTheActiveConnectionIsTheOneThatAnswers(t *testing.T) {
	app, _ := newSettingsApp(t)
	for range 200 {
		var wg sync.WaitGroup
		for _, name := range []string{"cloud", "local"} {
			wg.Go(func() { _, _ = app.Dispatch(context.Background(), "/provider "+name) })
		}
		wg.Wait()
		active := app.Settings().ActiveProvider
		want, err := app.connections.Provider(active)
		if err != nil {
			t.Fatal(err)
		}
		if app.providerSwitch.current() != want {
			t.Fatalf("the session shows %q, and the other connection answers", active)
		}
	}
}

func TestTheLastUpdateHasTheApprovalModeThatHolds(t *testing.T) {
	app, rec := newSettingsApp(t)
	var wg sync.WaitGroup
	for _, mode := range []string{"allow", "ask"} {
		wg.Go(func() {
			for range 50 {
				_, _ = app.Dispatch(context.Background(), "/approve "+mode)
			}
		})
	}
	wg.Wait()
	got := rec.updates()
	if len(got) == 0 || *got[len(got)-1].Settings != app.Settings() {
		t.Fatalf("the last of %d updates differs from %+v", len(got), app.Settings())
	}
}

func TestTheTerminalShowsSomebodyElsesChange(t *testing.T) {
	out := &strings.Builder{}
	r := NewTerminalRendererColor(out, false)
	r.On(HostEvent{Kind: HostSessionUpdated, Message: "model: cloud", By: localSurface})
	if out.String() != "" {
		t.Errorf("its own change printed twice: %q", out)
	}
	r.On(HostEvent{Kind: HostSessionUpdated, Message: "model: cloud", By: "phone"})
	if out.String() != "model: cloud (from phone)\n" {
		t.Errorf("printed %q", out)
	}
}
