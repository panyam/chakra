package host

import (
	"context"
	"testing"
	"time"

	"github.com/panyam/chakra/chakratest"
)

func TestAwaitPauseReturnsWhenTheTurnEnds(t *testing.T) {
	ctx := context.Background()
	pause := make(chan Pause, 1)
	prov := &midTurnProvider{StubProvider: says("all done"), deliver: func(app *App) {
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if r, err := app.AwaitPause(short); err == nil {
			t.Errorf("a running session is paused: %+v", r)
		}
		go func() {
			r, _ := app.AwaitPause(ctx)
			pause <- r
		}()
	}}
	app, _ := messageApp(t, prov)
	prov.app = app
	if r, err := app.AwaitPause(ctx); err != nil || r != (Pause{Activity: ActivityIdle}) {
		t.Errorf("a new session: %+v, %v", r, err)
	}
	if err := app.RunTurn(ctx, "go"); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-pause:
		if r != (Pause{Activity: ActivityIdle, Ended: HostTurnDone, Text: "all done"}) {
			t.Errorf("got %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("AwaitPause didn't return")
	}
}

func TestAwaitPauseEndsWithTheApp(t *testing.T) {
	got := make(chan error, 1)
	prov := &midTurnProvider{StubProvider: chakratest.NewStubProvider(chakratest.StubTurn{Text: "x"}), deliver: func(app *App) {
		go func() {
			_, err := app.AwaitPause(context.Background())
			got <- err
		}()
		time.Sleep(20 * time.Millisecond)
	}}
	app, _ := messageApp(t, prov)
	prov.app = app
	_ = app.RunTurn(context.Background(), "go")
	app.Close()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("AwaitPause outlived its App")
	}
}
