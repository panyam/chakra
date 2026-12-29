package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// listAll pages through the session with req, and returns the events and the
// last Next.
func listAll(t *testing.T, app *App, req ListEventsRequest) (evs []HostEvent, next string, pages int) {
	t.Helper()
	for {
		page, err := app.ListEvents(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		evs = append(evs, page.Events...)
		if !page.More {
			return evs, page.Next, pages
		}
		if page.Next == req.After {
			t.Fatalf("a page with more to read didn't move past %q", req.After)
		}
		req.After = page.Next
	}
}

// Any page size gives what Subscribe replays, in order, also when the session
// is longer than one scan of the store.
func TestListEvents_PagesAddUpToTheReplay(t *testing.T) {
	app, _ := longSession(t, store.NewInMemoryRunStore(), 100)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	want := cursorsOf(drain(t, app.Subscribe(ctx), HostTurnDone, 100))
	if len(want) <= scanPage {
		t.Fatalf("the session has %d events, want more than one scan of %d", len(want), scanPage)
	}
	for _, limit := range []int{1, 7, len(want), 10000} {
		got, next, _ := listAll(t, app, ListEventsRequest{Limit: limit})
		if len(got) < len(want) || !slices.Equal(cursorsOf(got[:len(want)]), want) {
			t.Errorf("limit %d gives %d events, want the replay's %d", limit, len(got), len(want))
		}
		if next != got[len(got)-1].Cursor {
			t.Errorf("limit %d ends at %q, want the last event's cursor", limit, next)
		}
	}
}

// A client lists with a filter and then follows. It sees each match once.
func TestListEvents_ThenSubscribeMissesAndRepeatsNothing(t *testing.T) {
	app, live := longSession(t, store.NewInMemoryRunStore(), 20)
	kinds := []string{string(HostUserInput), string(agent.EventTurnEnd)}
	got, next, pages := listAll(t, app, ListEventsRequest{Kinds: kinds, Limit: 7})
	if pages < 6 {
		t.Errorf("%d pages, want at least 6", pages)
	}
	var want []string
	for _, ev := range live {
		if matchesKind(ev, kinds) {
			c := mustParseCursor(ev.Cursor)
			c.run = app.RunID() // the first event went out before the run had an id
			want = append(want, c.String()+" "+eventSig(ev))
		}
	}
	if len(want) != 40 || !slices.Equal(cursorsOf(got), want) {
		t.Errorf("listed %v\nwant %v", cursorsOf(got), want)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := app.SubscribeFrom(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "live question"); err != nil {
		t.Fatal(err)
	}
	after := drain(t, ch, HostTurnDone, 1)
	i := slices.IndexFunc(after, func(ev HostEvent) bool { return ev.Kind == HostUserInput })
	if i < 0 || after[i].Message != "live question" {
		t.Errorf("following from the last page began with %v", cursorsOf(after))
	}
	if again, _, _ := listAll(t, app, ListEventsRequest{After: next, Kinds: kinds}); len(again) != 2 {
		t.Errorf("listing on from there gives %v, want the new turn's two", cursorsOf(again))
	}
}

func TestListEvents_StopsAtItsLimits(t *testing.T) {
	app, _ := longSession(t, store.NewInMemoryRunStore(), 4)
	inputs := ListEventsRequest{Kinds: []string{string(HostUserInput)}, Limit: 4}
	if page, err := app.ListEvents(context.Background(), inputs); err != nil || len(page.Events) != 4 || page.More {
		t.Errorf("a page that holds every match = %d events, more %v, %v", len(page.Events), page.More, err)
	}
	// One byte is less than any event, so each page has one.
	inputs.MaxBytes = 1
	if got, _, pages := listAll(t, app, inputs); len(got) != 4 || pages != 4 {
		t.Errorf("one-byte pages: %d events on %d pages, want 4 on 4", len(got), pages)
	}
	if page, err := app.ListEvents(context.Background(), ListEventsRequest{Kinds: []string{"no-such-kind"}}); err != nil || len(page.Events) != 0 || page.More || page.Next == "" {
		t.Errorf("an unknown kind = %+v, %v", page, err)
	}
	if _, err := app.ListEvents(context.Background(), ListEventsRequest{After: "3:another-run"}); !errors.Is(err, ErrCursorExpired) {
		t.Errorf("another run's cursor = %v, want ErrCursorExpired", err)
	}
}

// A filter that matches nothing in a very long run stops after maxScan
// events and says there is more.
func TestListEvents_AnEmptyPageCanHaveMore(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	app, _ := longSession(t, st, 1)
	evs := make([]agent.Event, maxScan+scanPage)
	for i := range evs {
		evs[i] = agent.Event{Kind: agent.EventTextDelta, Text: "x"}
	}
	evs = append(evs, agent.Event{Kind: agent.EventStuck})
	if _, err := st.AppendEvents(ctx, agent.AppendEventsRequest{RunID: app.RunID(), Events: evs}); err != nil {
		t.Fatal(err)
	}
	if err := app.AttachRun(ctx, app.RunID()); err != nil {
		t.Fatal(err)
	}
	req := ListEventsRequest{Kinds: []string{string(agent.EventStuck)}}
	if page, err := app.ListEvents(ctx, req); err != nil || len(page.Events) != 0 || !page.More {
		t.Errorf("first page = %d events, more %v, %v; want an empty page with more", len(page.Events), page.More, err)
	}
	if got, _, _ := listAll(t, app, req); len(got) != 1 {
		t.Errorf("paging on finds %d, want 1", len(got))
	}
}

func TestListEvents_WithoutAStore(t *testing.T) {
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	got, _, _ := listAll(t, app, ListEventsRequest{Kinds: []string{string(HostTurnDone)}, Limit: 1})
	if len(got) != 1 || got[0].Result.Text != "hi" {
		t.Errorf("turn-done = %+v", got)
	}
}

// Two sessions share a result store. Each one reads its own offloaded result
// and not the other's.
func TestToolResult_OnlyForARefTheSessionSaw(t *testing.T) {
	ctx := context.Background()
	results, runs := store.NewInMemoryToolResultStore(), store.NewInMemoryRunStore()
	run := func(text string) (*App, string) {
		srv := testutil.NewTestServer()
		srv.Register(core.TextTool[struct{}]("dump", "Dumps", func(core.ToolContext, struct{}) (string, error) { return text, nil }))
		ts := httptest.NewServer(srv.Handler(server.WithStreamableHTTP(true)))
		t.Cleanup(ts.Close)
		cfg := testConfig(ts.URL)
		cfg.Offload = &OffloadConfig{}
		app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithRunStore(runs), WithToolResultStore(results), WithProvider(chakratest.NewStubProvider(
			chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "dump", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
			chakratest.StubTurn{Text: "done"})))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		if err := app.RunTurn(ctx, "go"); err != nil {
			t.Fatal(err)
		}
		ends, _, _ := listAll(t, app, ListEventsRequest{Kinds: []string{string(agent.EventToolEnd)}})
		ref, ok := agent.OffloadedRef(ends[0].RunnerEvent.ToolResult)
		if !ok {
			t.Fatalf("the result wasn't offloaded: %+v", ends[0].RunnerEvent.ToolResult)
		}
		return app, ref
	}
	mine, theirs := strings.Repeat("mine ", 2000), strings.Repeat("theirs ", 2000)
	a, refA := run(mine)
	_, refB := run(theirs)
	if res, ok, err := a.ToolResult(ctx, refA); err != nil || !ok || res.Content[0].Text != mine {
		t.Errorf("own result: found %v, %v", ok, err)
	}
	if res, ok, err := a.ToolResult(ctx, refB); err != nil || ok || len(res.Content) != 0 {
		t.Errorf("another session's result: found %v, %v", ok, err)
	}
	if _, ok, err := a.ToolResult(ctx, "res:000000000000"); err != nil || ok {
		t.Errorf("unknown ref: found %v, %v", ok, err)
	}
}
