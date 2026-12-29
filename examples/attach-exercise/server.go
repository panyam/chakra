package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/mcpkit/core"
)

const (
	task   = "Deploy the site."
	answer = "The site is live at version 42."
)

// demo is the server under test. Its model asks to run deploy, which needs an
// approval, then gives answer.
type demo struct {
	url   string
	close func()
	// started is closed when deploy begins. deploy then waits for finish, so
	// a client killed in between is always killed in the middle of the turn.
	started chan struct{}
	finish  func()
}

// newDemo starts the server. The two switches break one step each, so a test
// can check that the step notices.
func newDemo(noApproval, noWait bool) *demo {
	d := &demo{started: make(chan struct{})}
	release := make(chan struct{})
	var once sync.Once
	d.finish = func() { once.Do(func() { close(release) }) }
	if noWait {
		d.finish()
	}
	build := func(context.Context) (*host.App, error) {
		tools := agent.NewFuncSource()
		err := agent.AddFunc(tools, "deploy", "Deploys the site.", func(ctx context.Context, _ struct{}) (string, error) {
			close(d.started)
			select {
			case <-release:
				return "deployed version 42", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
		if err != nil {
			return nil, err
		}
		mode := "ask"
		if noApproval {
			mode = "allow"
		}
		model := chakratest.NewStubProvider(
			chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "deploy", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
			chakratest.StubTurn{Text: answer},
		)
		return host.NewApp(&host.Config{Approval: &host.ApprovalConfig{Mode: mode}}, io.Discard, strings.NewReader(""),
			host.WithProvider(model), host.WithToolSource("site", tools), host.WithElicitationUI(leaveToClients))
	}
	mgr := server.NewSessionManager(build)
	srv := httptest.NewServer(server.HandlerWithSessions(mgr))
	d.url = srv.URL
	d.close = func() {
		d.finish()
		srv.CloseClientConnections()
		mgr.CloseAll()
		srv.Close()
	}
	return d
}

// leaveToClients never answers an ask, so a client has to.
func leaveToClients(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}
