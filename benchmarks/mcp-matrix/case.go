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
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/server"
)

// Case is one MCP feature exercised end to end, through host.App as
// agentchat runs it. Each run gets a fresh code the model can't guess. The
// case's server hands the code out only through the feature under test, so
// the code in the answer shows the feature worked.
type Case struct {
	// Name is the table row, such as "tool-call/text".
	Name string

	// Task is what the user asks the model.
	Task string

	// Then, when set, is a second turn, asked after Fixture.Between returns.
	// The answer the case grades is Then's.
	Then string

	// Fixture builds the case's MCP server for one run, around that run's
	// code.
	Fixture func(code string) Fixture

	// Tool is the tool the model must call. The case fails if it never
	// calls it, even when the answer holds the code.
	Tool string

	// Script is the scripted model's turns for one run. On the stub
	// column, a case that fails means the harness or the host broke.
	Script func(code string) []chakratest.StubTurn

	// Config, when set, edits the host's config before the host starts.
	Config func(*host.Config)

	// User, when set, plays the user. It answers every elicitation the
	// server sends, the way a person would in agentchat's prompt.
	User agent.ElicitationUI

	// Delivered, when set, reads the run's code, the requests the model got
	// and what its provider says it sends. It says what didn't reach the
	// model, or "" when everything did. The answer alone can't show it, since the stub
	// column's script answers with the code whatever it got. So the row
	// fails with this reason on every column, even when the answer holds
	// the code.
	Delivered func(code string, reqs []agent.ProviderRequest, caps agent.Capabilities) string
}

// Fixture is one run's server, and what the run does around it.
type Fixture struct {
	Server *server.Server

	// Ready, when set, runs once the host has connected, before the first
	// turn.
	Ready func(ctx context.Context, app *host.App) error

	// Between, when set, runs after Task's turn and before Then's.
	Between func(ctx context.Context, app *host.App) error

	// Missing, when set, says which step of the feature the server never
	// saw, or "" when it saw them all. Like Case.Delivered, it fails the
	// row on every column, since a script can say the code without the
	// feature running.
	Missing func() string

	// Files, when set, are written into a fresh directory that the host
	// gets as its one workspace root, by name and contents.
	Files map[string]string
}

// serve is the Fixture for a case whose server is all it needs.
func serve(srv *server.Server) Fixture { return Fixture{Server: srv} }

// newCode returns a short random hex code.
func newCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// outcome is what one run produced: every runner event across its turns,
// and the graded turn's result or error.
type outcome struct {
	events []agent.Event
	turn   *agent.TurnResult
	err    error
}

// check is one thing a run must show. It returns "" when the run shows it,
// and otherwise the reason the cell reports.
type check func(outcome) string

// checks are the run's checks, in the order a failing cell reports them.
// A turn error comes first, so a dead API key reads as itself rather than
// as a model that never called the tool. What the host failed to deliver,
// or the server never saw, comes before the answer, since it says why the
// answer lacks the code.
func (c Case) checks(code string, rec *recorder, p agent.Provider, fx Fixture) []check {
	cs := []check{noTurnError, calledTool(c.Tool)}
	if c.Delivered != nil {
		cs = append(cs, func(outcome) string { return c.Delivered(code, rec.requests(), agent.CapabilitiesOf(p)) })
	}
	if fx.Missing != nil {
		cs = append(cs, func(outcome) string { return fx.Missing() })
	}
	return append(cs, answerHas(code))
}

func noTurnError(o outcome) string {
	if o.err != nil {
		return shortErr(o.err.Error())
	}
	return ""
}

func calledTool(name string) check {
	return func(o outcome) string {
		for _, e := range o.events {
			if e.Kind == agent.EventToolBegin && e.ToolCall != nil && e.ToolCall.Name == name {
				return ""
			}
		}
		return fmt.Sprintf("never called %s", name)
	}
}

func answerHas(code string) check {
	return func(o outcome) string {
		switch {
		case o.turn == nil:
			return "no answer"
		case !strings.Contains(o.turn.Text, code):
			return "answer lacks the code"
		}
		return ""
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
