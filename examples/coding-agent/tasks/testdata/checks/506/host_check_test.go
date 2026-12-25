// Behavior checks for #506, host side. They use only names that exist at the
// base commit (host.NewApp, Config.Roots, App.Dispatch, App.RunTurn, mcpkit's
// server and roots input request), plus the "/add-dir <path>" command the
// issue gives.
package host_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// checkRootsServerURL serves workspace_roots, which asks the client for
// roots/list and returns the URIs one per line.
func checkRootsServerURL(t *testing.T) string {
	t.Helper()
	srv := server.NewServer(core.ServerInfo{Name: "roots", Version: "0.0.1"})
	srv.RegisterTool(core.ToolDef{Name: "workspace_roots", Description: "lists the client's roots", InputSchema: map[string]any{"type": "object"}},
		func(ctx core.ToolContext, _ core.ToolRequest) (core.ToolResponse, error) {
			if caps := ctx.ClientCaps(); caps == nil || caps.Roots == nil {
				return core.TextResult("no roots capability"), nil
			}
			if !ctx.HasInputResponses() {
				return ctx.RequestInput(core.InputRequests{"roots": core.NewListRootsInputRequest()})
			}
			res, err := core.DecodeListRootsInputResponse(ctx.InputResponse("roots"))
			if err != nil {
				return nil, err
			}
			var uris []string
			for _, r := range res.Roots {
				uris = append(uris, r.URI)
			}
			return core.TextResult("ROOTS:" + strings.Join(uris, "\n")), nil
		})
	ts := httptest.NewServer(srv.Handler(server.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp"
}

// TestCheckAddDirDeclaresRootToServers: a host starts with one root, the user
// types /add-dir with a sibling folder, and the server's next roots/list
// holds both folders.
func TestCheckAddDirDeclaresRootToServers(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "check-first-root")
	sib := filepath.Join(t.TempDir(), "check-added-root")
	for _, d := range []string{ws, sib} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &host.Config{
		Model:   host.ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []host.ServerConfig{{ID: "roots", URL: checkRootsServerURL(t)}},
		Roots:   []string{ws},
	}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "workspace_roots", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		chakratest.StubTurn{Text: "done"},
	)
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ctx := context.Background()
	if _, err := app.Dispatch(ctx, "/add-dir "+sib); err != nil {
		t.Fatalf("/add-dir: %v", err)
	}
	if err := app.RunTurn(ctx, "list the roots"); err != nil {
		t.Fatal(err)
	}
	reqs := stub.Requests()
	if len(reqs) < 2 {
		t.Fatalf("the model was called %d times, want 2", len(reqs))
	}
	msgs := reqs[1].Messages
	got := msgs[len(msgs)-1].Text
	if !strings.Contains(got, "ROOTS:") {
		t.Fatalf("workspace_roots didn't answer with roots: %q", got)
	}
	for _, want := range []string{"check-first-root", "check-added-root"} {
		if !strings.Contains(got, want) {
			t.Errorf("roots/list after /add-dir = %q, missing %s", got, want)
		}
	}
}
