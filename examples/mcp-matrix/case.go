// Package matrix runs MCP feature cases against models and prints which
// feature works on which model (mission #487).
package matrix

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// Case is one MCP feature exercised end to end. Each run gets a fresh code
// the model can't guess. The case's server hands the code out only through
// the feature under test, so the code in the answer shows the feature
// worked.
type Case struct {
	// Name is the table row, such as "tool-call/text".
	Name string

	// Task is what the user asks the model.
	Task string

	// Server builds the case's MCP server for one run, around that run's
	// code.
	Server func(code string) *server.Server

	// Tool is the tool the model must call. The case fails if it never
	// calls it, even when the answer holds the code.
	Tool string

	// Script is the scripted model's turns for one run. On the stub
	// column, a case that fails means the harness or the host broke.
	Script func(code string) []chakratest.StubTurn

	// Delivered, when set, reads the run's code, the requests the model got
	// and what its provider says it sends. It says what didn't reach the
	// model, or "" when everything did. The answer alone can't show it, since the stub
	// column's script answers with the code whatever it got. So the row
	// fails with this reason on every column, even when the answer holds
	// the code.
	Delivered func(code string, reqs []agent.ProviderRequest, caps agent.Capabilities) string
}

// newCode returns a short random hex code.
func newCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// connect starts srv in-process and returns a connected client and a
// function that closes it.
func connect(ctx context.Context, srv *server.Server) (*client.Client, func(), error) {
	c := client.NewClient("memory://", core.ClientInfo{Name: "mcp-matrix", Version: "0.1.0"},
		client.WithTransport(server.NewInProcessTransport(srv)))
	if err := c.Connect(ctx); err != nil {
		return nil, nil, fmt.Errorf("matrix: connecting to the case's server: %w", err)
	}
	return c, func() { _ = c.Close() }, nil
}

// suiteCase turns one run of c into an eval.SuiteCase. Its scorers name
// the first thing missing, so a table cell can say why it failed.
func (c Case) suiteCase(tools agent.ToolSource, code string) eval.SuiteCase {
	return eval.SuiteCase{
		Scenario: eval.Scenario{Name: c.Name, Turns: []string{c.Task}, Tools: tools, MaxSteps: 6},
		Scorers: func(agent.Provider) []eval.Scorer {
			return []eval.Scorer{calledTool(c.Tool), answerHas(code)}
		},
	}
}

type scorer func(eval.Result) eval.Score

func (s scorer) Score(r eval.Result) eval.Score { return s(r) }

func calledTool(name string) eval.Scorer {
	return scorer(func(r eval.Result) eval.Score {
		for _, e := range r.Events {
			if e.Kind == agent.EventToolBegin && e.ToolCall != nil && e.ToolCall.Name == name {
				return eval.Score{Name: "called", Pass: true, Value: 1}
			}
		}
		return eval.Score{Name: "called", Detail: fmt.Sprintf("never called %s", name)}
	})
}

func answerHas(code string) eval.Scorer {
	return scorer(func(r eval.Result) eval.Score {
		if r.Turn == nil {
			msg := "no answer"
			if r.Err != nil {
				msg = "no answer: " + firstLine(r.Err.Error())
			}
			return eval.Score{Name: "code", Detail: msg}
		}
		if !strings.Contains(r.Turn.Text, code) {
			return eval.Score{Name: "code", Detail: "answer lacks the code", Want: code}
		}
		return eval.Score{Name: "code", Pass: true, Value: 1, Want: code}
	})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
