package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// auditSession runs the scripted turns as maya under a policy by tool name:
// send asks, wipe is denied, and the rest is allowed. The user approves every
// question about "ok@" and declines the others.
func auditSession(t *testing.T, st agent.RunStore, cfg *Config, turns ...chakratest.StubTurn) *App {
	t.Helper()
	type in struct {
		To string `json:"to"`
	}
	src := agent.NewFuncSource()
	add := func(name string, fn func(context.Context, in) (string, error)) {
		if err := agent.AddFunc(src, name, name, fn); err != nil {
			t.Fatal(err)
		}
	}
	ok := func(context.Context, in) (string, error) { return "ok", nil }
	add("read", ok)
	add("send", ok)
	add("wipe", ok)
	add("crash", func(context.Context, in) (string, error) { return "", errors.New("disk full") })
	if err := agent.AddFunc(src, "peek", "peek", ok, agent.ReadOnly()); err != nil {
		t.Fatal(err)
	}
	add("check", func(ctx context.Context, i in) (string, error) {
		_, err := agent.CallTool(ctx, "peek", core.NewRawJSON([]byte(`{"to":"`+i.To+`"}`)))
		return "checked", err
	})
	policy := PolicyConfig{
		Decider: agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
			switch req.Call.Call.Name {
			case "send":
				return agent.PolicyDecision{Ask: true, Policy: "ask-mail", Reason: "mail leaves the company"}, nil
			case "wipe":
				return agent.PolicyDecision{Policy: "no-wipe", Reason: "nobody may wipe"}, nil
			}
			return agent.PolicyDecision{Allow: true}, nil
		}),
		Principal: func(context.Context) *core.Claims { return &core.Claims{Subject: "maya"} },
		ActingAs:  func(_ context.Context, source string) string { return "maya@" + source },
	}
	ui := func(_ context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
		if strings.Contains(req.Message, "ok@") {
			return core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
		}
		return core.ElicitationResult{Action: "decline"}, nil
	}
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider(turns...)),
		WithToolSource("office", src), WithPolicy(policy), WithElicitationUI(ui), WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

func calls(cs ...agent.ToolCall) chakratest.StubTurn { return chakratest.StubTurn{ToolCalls: cs} }

func toolCall(id, name, args string) agent.ToolCall {
	return agent.ToolCall{ID: id, Name: name, Args: core.NewRawJSON([]byte(args))}
}

func offlineConfig() *Config {
	return &Config{Model: ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}}
}

// The decision is in the store and not on the session's stream. So every
// stored event after it still has the cursor a live subscriber saw.
func TestDecisionsLeaveCursorsAlone(t *testing.T) {
	st := store.NewInMemoryRunStore()
	app := auditSession(t, st, offlineConfig(), calls(toolCall("c1", "read", `{}`)), chakratest.StubTurn{Text: "done"})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	live := persistedCursors(t, app)
	again := auditSession(t, st, offlineConfig())
	if err := again.AttachRun(context.Background(), app.RunID()); err != nil {
		t.Fatal(err)
	}
	if replayed := persistedCursors(t, again); live != replayed || live == "" {
		t.Errorf("live:\n%s\nreplayed:\n%s", live, replayed)
	}
}

func persistedCursors(t *testing.T, app *App) string {
	t.Helper()
	page, err := app.ListEvents(context.Background(), ListEventsRequest{Kinds: []string{"tool-begin", "tool-end", "turn-end", string(HostTurnDone)}})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, ev := range page.Events {
		fmt.Fprintf(&b, "%s %s %s\n", ev.Kind, ev.RunnerEvent.Kind, strings.SplitN(ev.Cursor, ":", 2)[0])
	}
	return b.String()
}
