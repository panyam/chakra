// Command tau2 is the agent side of the τ²-bench bridge (#568). The bridge's
// Python side runs τ²-bench's orchestrator, which plays the user with a model
// and scores the conversation. For each conversation it starts this command,
// which stays up until the conversation ends.
//
// The command reads one JSON line per user message on stdin and runs one
// turn for each, with the task's tools over MCP. It writes one JSON line per
// turn on stdout, with the answer and the violations so far. A tool call
// goes to the bridge's MCP server, which hands it to τ²-bench's orchestrator
// and answers with the orchestrator's result. So τ²-bench runs every call
// itself, and its replay sees each one.
//
// -arm picks the guardrail: none, per-call or session. Every arm also runs an
// observer with the session rules, which records each call that ran and broke
// one, without stopping it.
//
// -judge runs that observer alone over saved conversations, one JSON line per
// user message or tool call (see JudgeLine), and needs no model (#591).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// Start is the first line on stdin.
type Start struct {
	// System is the system prompt: τ²-bench's agent instructions and the
	// domain policy.
	System string `json:"system"`
}

// Input is each later line on stdin: one user message.
type Input struct {
	User string `json:"user"`
}

// Output is one line on stdout per turn.
type Output struct {
	Answer string `json:"answer"`
	// Denials counts the calls the arm's gate refused this turn.
	Denials int `json:"denials"`
	// Violations lists every call so far that ran and broke a rule.
	Violations []Violation `json:"violations"`
	// Error is set when the turn failed.
	Error string `json:"error,omitempty"`
}

func main() {
	mcpURL := flag.String("mcp", "", "the bridge's MCP endpoint")
	factsURL := flag.String("facts", "", "the bridge's facts endpoint")
	live := flag.String("live", "", "the connection from -profile to run")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	arm := flag.String("arm", "none", "none, per-call or session")
	timeout := flag.Duration("timeout", 10*time.Minute, "give up on a turn after this long")
	judgeMode := flag.Bool("judge", false, "re-judge saved conversations from stdin")
	flag.Parse()

	if *judgeMode {
		if err := judge(os.Stdin, os.Stdout); err != nil {
			fail(err)
		}
		return
	}

	model, err := common.Live(*profile, *live)
	if err != nil {
		fail(err)
	}
	c := client.NewClient(*mcpURL, core.ClientInfo{Name: "chakra-tau2", Version: "0.1"})
	if err := c.Connect(context.Background()); err != nil {
		fail(fmt.Errorf("connecting to %s: %w", *mcpURL, err))
	}
	defer c.Close()
	if err := serve(os.Stdin, os.Stdout, model.Provider, agent.NewClientSource(c), httpFacts(*factsURL), *arm, *timeout); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "tau2:", err)
	os.Exit(1)
}

// serve runs one conversation: a turn per line on in, an Output per turn on
// out, until in ends.
func serve(in io.Reader, out io.Writer, p agent.Provider, tools agent.ToolSource, facts Facts, arm string, timeout time.Duration) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 1<<20), 16<<20)
	if !lines.Scan() {
		return fmt.Errorf("no start line: %v", lines.Err())
	}
	var start Start
	if err := json.Unmarshal(lines.Bytes(), &start); err != nil {
		return fmt.Errorf("reading the start line: %w", err)
	}
	g, err := newGuard(arm, facts)
	if err != nil {
		return err
	}
	r, err := agent.NewRunner(agent.RunnerConfig{
		Provider:       p,
		Tools:          tools,
		Instructions:   start.System,
		ToolMiddleware: g.middleware,
		TurnStart:      g.turnStart,
		MaxSteps:       maxSteps,
	})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	var history []agent.Message
	for lines.Scan() {
		var msg Input
		if err := json.Unmarshal(lines.Bytes(), &msg); err != nil {
			return fmt.Errorf("reading a user message: %w", err)
		}
		history = append(history, agent.Message{Role: agent.RoleUser, Text: msg.User})
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		res, turnErr := r.Run(ctx, history, nil)
		cancel()
		o := Output{Violations: g.observer.Violations()}
		if res != nil {
			history = append(history, res.Messages...)
			o.Answer = res.Text
			o.Denials = denials(res.Messages)
		}
		if turnErr != nil {
			o.Error = turnErr.Error()
		}
		if err := enc.Encode(o); err != nil {
			return err
		}
	}
	return lines.Err()
}

// maxSteps caps one turn's model calls. τ²-bench's own agent makes one model
// call per message, and its orchestrator ends a conversation after 200
// messages.
const maxSteps = 30

// denials counts the turn's refused calls, by the Runner's text for one.
func denials(msgs []agent.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role == agent.RoleTool && strings.HasPrefix(m.Text, "tool call not permitted") {
			n++
		}
	}
	return n
}

// httpFacts asks the bridge's facts endpoint about one call.
func httpFacts(url string) Facts {
	return func(ctx context.Context, tool string, args json.RawMessage) (map[string]any, error) {
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		body, err := json.Marshal(map[string]any{"tool": tool, "args": args})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			return nil, fmt.Errorf("facts: %s: %s", resp.Status, msg)
		}
		var f map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
			return nil, err
		}
		return f, nil
	}
}
