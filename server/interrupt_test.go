package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/mcpkit/core"
	mcpserver "github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

// blockServer serves an MCP tool named block that runs until it is cancelled.
func blockServer(t *testing.T) string {
	t.Helper()
	srv := testutil.NewTestServer()
	srv.Register(core.TextTool[struct{}]("block", "Blocks until cancelled",
		func(ctx core.ToolContext, _ struct{}) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}))
	ts := httptest.NewServer(srv.Handler(mcpserver.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp"
}

// A client on another machine reads the call ids off Watch and stops one of
// two parallel calls, then the rest.
func TestInterruptToolCallsOverTheWire(t *testing.T) {
	call := func(id string) agent.ToolCall {
		return agent.ToolCall{ID: id, Name: "block", Args: core.NewRawJSON(json.RawMessage(`{}`))}
	}
	cfg := &host.Config{
		Servers: []host.ServerConfig{{ID: "srv", URL: blockServer(t)}},
		Model:   host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"},
	}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("c1"), call("c2")}},
		chakratest.StubTurn{Text: "answer"})))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(app))
	t.Cleanup(func() { app.Close(); srv.Close() })
	client := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	interrupt := func(turn string, ids ...string) []string {
		t.Helper()
		resp, err := client.InterruptToolCalls(ctx, connect.NewRequest(&webv1.InterruptToolCallsRequest{TurnId: turn, CallIds: ids}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetCallIds()
	}
	if got := interrupt(""); len(got) != 0 {
		t.Fatalf("with no turn running it stopped %v", got)
	}

	stream, err := client.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	sent := submitRPC(client, "go", "t1")
	begun, cancelled := 0, []string{}
	for len(cancelled) < 2 && stream.Receive() {
		if stream.Msg().GetKind() != string(host.HostRunnerEvent) {
			continue
		}
		var ev host.HostEvent
		if err := json.Unmarshal(stream.Msg().GetPayload(), &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.RunnerEvent.Kind {
		case agent.EventToolBegin:
			if begun++; begun < 2 {
				continue
			}
			if got := interrupt("an-older-turn"); len(got) != 0 {
				t.Errorf("another turn's id stopped %v", got)
			}
			if got := interrupt("t1", "c1"); !slices.Equal(got, []string{"c1"}) {
				t.Errorf("stopping c1 stopped %v", got)
			}
		case agent.EventToolCancelled:
			cancelled = append(cancelled, ev.RunnerEvent.ToolCall.ID)
			if len(cancelled) == 1 {
				if got := interrupt(""); !slices.Equal(got, []string{"c2"}) {
					t.Errorf("stopping the rest stopped %v, want c2", got)
				}
			}
		}
	}
	if !slices.Equal(cancelled, []string{"c1", "c2"}) {
		t.Errorf("cancelled %v, want c1 then c2 (stream: %v)", cancelled, stream.Err())
	}
	if err := <-sent; err != nil {
		t.Errorf("the turn ended with %v, want it to go on without the tools", err)
	}
}

func TestCommandRPCs(t *testing.T) {
	client, _ := newTurnServer(t, newHoldProvider())
	ctx := context.Background()
	list, err := client.ListCommands(ctx, connect.NewRequest(&webv1.ListCommandsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*webv1.CommandInfo{}
	for _, c := range list.Msg.GetCommands() {
		if c.GetHelp() == "" {
			t.Errorf("/%s has no help", c.GetName())
		}
		byName[c.GetName()] = c
	}
	if c := byName["sessions"]; !c.GetCompletes() {
		t.Errorf("sessions = %v, want completes", c)
	}
	if c := byName["quit"]; c == nil || c.GetCompletes() || !slices.Contains(c.GetAliases(), "exit") {
		t.Errorf("quit = %v, want the exit alias and no completion", c)
	}

	complete := func(name, prefix string) ([]string, error) {
		resp, err := client.CompleteCommand(ctx, connect.NewRequest(&webv1.CompleteCommandRequest{Name: name, Prefix: prefix}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetValues(), nil
	}
	for _, name := range []string{"sessions", "/sessions"} {
		if got, err := complete(name, "mo"); err != nil || !slices.Equal(got, []string{"more"}) {
			t.Errorf("complete %q mo = %v, %v; want more", name, got, err)
		}
	}
	if got, err := complete("quit", ""); err != nil || len(got) != 0 {
		t.Errorf("complete quit = %v, %v; want nothing", got, err)
	}
	if _, err := complete("nope", ""); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("complete an unknown command = %v, want InvalidArgument", err)
	}
}
