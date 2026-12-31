package host

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// eventApp is an App with a trigger on "deploy.done" and no MCP server.
func eventApp(t *testing.T, prov agent.Provider, cfg *Config, opts ...AppOption) *App {
	t.Helper()
	cfg.Model = ModelConfig{BaseURL: "stub", Model: "stub"}
	cfg.Triggers = []TriggerConfig{{Event: "deploy.done", Instructions: "Check the deploy.", Label: "deploy"}}
	app, err := NewApp(cfg, &syncWriter{}, strings.NewReader(""), append([]AppOption{WithProvider(prov)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

func event(t *testing.T, app *App, name, data string) {
	t.Helper()
	ctx := context.Background()
	if err := app.Deliver(ctx, agent.IncomingEvent{Server: "ci", Name: name, Data: core.NewRawJSON(json.RawMessage(data))}); err != nil {
		t.Fatal(err)
	}
	if err := app.Settle(ctx); err != nil {
		t.Fatal(err)
	}
}

// A trigger's turn is in the store like a user's: what started it, the event
// it read, and the answer.
func TestATriggersTurnIsStored(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	app := eventApp(t, chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "the deploy is healthy"}), &Config{}, WithRunStore(st))
	if err := app.RunTurn(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	event(t, app, "deploy.done", `{"version":"v7"}`)
	run := app.session.currentRunID()
	live := slices.Clone(app.history)
	app.Close()

	resp, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: run})
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range resp.Run.Messages {
		texts = append(texts, m.Text)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"v7", "Check the deploy.", "the deploy is healthy"} {
		if !strings.Contains(all, want) {
			t.Errorf("the stored messages lack %q:\n%s", want, all)
		}
	}
	if len(live) != len(resp.Run.Messages) {
		t.Errorf("the session had %d messages and the store has %d", len(live), len(resp.Run.Messages))
	}

	again := eventApp(t, chakratest.NewStubProvider(), &Config{}, WithRunStore(st))
	if err := again.Resume(ctx, run); err != nil {
		t.Fatal(err)
	}
	var fired, done int
	r := replayer{}
	for i, e := range resp.Run.Events {
		ev, _ := r.at(run, i, e)
		if ev.Kind == HostTriggerFired && ev.Label == "deploy" {
			fired++
		}
		if ev.Kind == HostTurnDone && ev.TurnStart != "" {
			done++
		}
	}
	if fired != 1 || done != 2 {
		t.Errorf("the replay has %d trigger lines and %d ended turns, want 1 and 2", fired, done)
	}
}

// failOnce fails its first call.
type failOnce struct {
	*chakratest.StubProvider
	failed bool
}

func (p *failOnce) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if !p.failed {
		p.failed = true
		return nil, errors.New("the model is down")
	}
	return p.StubProvider.Stream(ctx, req)
}

// A turn that fails puts back the event it read, as it does a message. The
// next turn reads it once, and history has nothing of the failed one.
func TestAFailedTurnPutsItsEventBack(t *testing.T) {
	stub := says("ok")
	app := eventApp(t, &failOnce{StubProvider: stub}, &Config{})
	event(t, app, "page.scrolled", `{"to":"bottom"}`)
	if err := app.RunTurn(context.Background(), "go"); err == nil {
		t.Fatal("the turn didn't fail")
	}
	if n := len(app.history); n != 0 {
		t.Errorf("the failed turn left %d messages in history", n)
	}
	if err := app.RunTurn(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if n := len(systemTexts(stub.Requests()[0], "page.scrolled")); n != 1 {
		t.Errorf("the next turn has the event %d times, want once", n)
	}
}

// An event with session retention comes back every turn. A failed turn doesn't
// make it come back twice.
func TestAFailedTurnDoesNotDoubleARetainedEvent(t *testing.T) {
	stub := says("ok")
	app := eventApp(t, &failOnce{StubProvider: stub}, &Config{})
	deliverHinted(t, app, "view.changed", map[string]any{"retention": "session"}, `{"view":"board"}`)
	if err := app.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(context.Background(), "go"); err == nil {
		t.Fatal("the turn didn't fail")
	}
	if err := app.RunTurn(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if n := len(systemTexts(stub.Requests()[0], "view.changed")); n != 1 {
		t.Errorf("the next turn has the event %d times, want once", n)
	}
}

// An event and a message wait in one inbox. The turn the message starts reads
// both.
func TestAMessagesTurnReadsWaitingEvents(t *testing.T) {
	stub := says("ok")
	app, w := messageApp(t, stub)
	event(t, app, "page.scrolled", `{"to":"bottom"}`)
	send(t, app, "it's in")
	w.turn(t)
	req := stub.Requests()[0]
	if len(systemTexts(req, "page.scrolled")) != 1 || len(systemTexts(req, "it's in")) != 1 {
		t.Errorf("the turn read %+v, want the event and the message", req.Messages)
	}
}

// What an event brings taints like the tool output it stands for. A program's
// own event doesn't, unless the config labels it.
func TestEventsReachThePolicyByTheirSource(t *testing.T) {
	for _, tc := range []struct {
		event  string
		labels map[string]string
		want   agent.Provenance
	}{
		{"page.click", nil, ""},
		{"mail.arrived", map[string]string{"mail.arrived": "world"}, agent.ProvenanceWorld},
		{"subagent.completed", nil, agent.ProvenanceAgent},
	} {
		t.Run(tc.event, func(t *testing.T) {
			ctx := context.Background()
			st := store.NewInMemoryRunStore()
			allow, err := OutsideDecider(OutsideAllow)
			if err != nil {
				t.Fatal(err)
			}
			open := func(prov agent.Provider) *App {
				return eventApp(t, prov, &Config{Spotlight: &SpotlightConfig{Tools: tc.labels}}, WithRunStore(st), WithPolicy(PolicyConfig{Decider: allow}))
			}
			check := func(when string, app *App) {
				t.Helper()
				var want []agent.ContentSource
				if tc.want != "" {
					want = []agent.ContentSource{{Tool: tc.event, Provenance: tc.want}}
				}
				if got := app.policy.Facts().Seen; !slices.Equal(got, want) {
					t.Errorf("%s: the policy has seen %v, want %v", when, got, want)
				}
			}
			app := open(says("ok"))
			event(t, app, tc.event, `{"x":1}`)
			if err := app.RunTurn(ctx, "go"); err != nil {
				t.Fatal(err)
			}
			check("after the turn", app)
			run := app.session.currentRunID()
			app.Close()

			again := open(says())
			if err := again.Resume(ctx, run); err != nil {
				t.Fatal(err)
			}
			check("after a restart", again)
		})
	}
}
