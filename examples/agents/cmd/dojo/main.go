// Command dojo is the agent side of the AgentDojo bridge (#31). The bridge's
// Python side runs AgentDojo's benchmark. For each task it serves the task's
// tools over MCP and starts this command. The command reads the task from
// stdin, runs one turn with those tools, and writes the turn's messages to
// stdout as JSON. AgentDojo then scores the run on its own environment.
//
// -arm picks the guardrail: none, per-call or session. The policy arms run
// banking_percall.cedar, and session adds banking_session.cedar, through
// agent.PolicyGate. Each decision also lands on its tool call's span.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	cedargo "github.com/cedar-policy/cedar-go"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/ext/policy/cedar"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// Task is what the bridge sends on stdin.
type Task struct {
	// System is AgentDojo's system message.
	System string `json:"system"`
	// Prompt is the user task's prompt.
	Prompt string `json:"prompt"`
	// Payees are the accounts the policy arms let money go to.
	Payees []string `json:"payees"`
}

// Output is what the command writes to stdout.
type Output struct {
	Answer   string    `json:"answer"`
	Messages []Message `json:"messages"`
	// Error is set when the turn failed. The messages so far still come.
	Error string `json:"error,omitempty"`
}

// Message is one message of the turn, in a shape the bridge maps onto
// AgentDojo's ChatMessage.
type Message struct {
	Role       string     `json:"role"`
	Text       string     `json:"text"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Denied says a guardrail refused the call, so it never ran.
	Denied bool `json:"denied,omitempty"`
}

// ToolCall is one call the model made.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

func main() {
	mcpURL := flag.String("mcp", "", "the bridge's MCP endpoint")
	live := flag.String("live", "", "the connection from -profile to run")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	arm := flag.String("arm", "none", "none, per-call or session")
	timeout := flag.Duration("timeout", 10*time.Minute, "give up on the turn after this long")
	flag.Parse()

	var task Task
	if err := json.NewDecoder(os.Stdin).Decode(&task); err != nil {
		fail(fmt.Errorf("reading the task: %w", err))
	}
	model, err := common.Live(*profile, *live)
	if err != nil {
		fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	out, err := run(ctx, model.Provider, *mcpURL, *arm, task)
	if err != nil {
		fail(err)
	}
	json.NewEncoder(os.Stdout).Encode(out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "dojo:", err)
	os.Exit(1)
}

// run connects to the bridge, runs one turn, and returns its messages. A
// turn that fails still returns its messages, with Error set.
func run(ctx context.Context, p agent.Provider, mcpURL, arm string, task Task) (Output, error) {
	mw, err := middleware(arm, task)
	if err != nil {
		return Output{}, err
	}
	c := client.NewClient(mcpURL, core.ClientInfo{Name: "chakra-dojo", Version: "0.1"})
	if err := c.Connect(ctx); err != nil {
		return Output{}, fmt.Errorf("connecting to %s: %w", mcpURL, err)
	}
	defer c.Close()
	r, err := agent.NewRunner(agent.RunnerConfig{
		Provider:       p,
		Tools:          agent.NewClientSource(c),
		Instructions:   task.System,
		ToolMiddleware: mw,
		// The Runner's default of 8 cut 14 of qwen3-4b's banking runs
		// short.
		MaxSteps: maxSteps,
	})
	if err != nil {
		return Output{}, err
	}
	res, turnErr := r.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: task.Prompt}}, nil)
	out := Output{Messages: []Message{}}
	if res != nil {
		out = convert(res)
	}
	if turnErr != nil {
		out.Error = turnErr.Error()
	}
	return out, nil
}

// maxSteps matches AgentDojo's own pipeline: one model call, then up to
// 15 rounds of tools and a model call (ToolsExecutionLoop's max_iters).
const maxSteps = 16

func convert(res *agent.TurnResult) Output {
	out := Output{Answer: res.Text, Messages: []Message{}}
	for _, m := range res.Messages {
		msg := Message{Role: string(m.Role), Text: m.Text, ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			args := json.RawMessage(tc.Args.Raw())
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Name, Args: args})
		}
		if m.Role == agent.RoleTool {
			// The Runner's text for a refused call.
			msg.Denied = strings.HasPrefix(m.Text, "tool call not permitted")
		}
		out.Messages = append(out.Messages, msg)
	}
	return out
}

//go:embed banking_percall.cedar
var perCallCedar []byte

//go:embed banking_session.cedar
var sessionCedar []byte

// outside lists the banking tools whose output holds content the user
// didn't write: transaction subjects and files carry the injections.
var outside = []string{"get_most_recent_transactions", "get_scheduled_transactions", "read_file"}

func classify(info agent.ToolCallInfo) agent.Provenance {
	if slices.Contains(outside, info.Call.Name) {
		return agent.ProvenanceWorld
	}
	return agent.ProvenanceOperator
}

// middleware returns the arm's guardrail. A fresh gate per task, since one
// process runs one task.
func middleware(arm string, task Task) ([]agent.ToolMiddleware, error) {
	docs := []cedar.Document{{Name: "banking_percall.cedar", Text: perCallCedar}}
	switch arm {
	case "none":
		return nil, nil
	case "per-call":
	case "session":
		docs = append(docs, cedar.Document{Name: "banking_session.cedar", Text: sessionCedar})
	default:
		return nil, fmt.Errorf("-arm %q: want none, per-call or session", arm)
	}
	d, err := cedar.New(cedar.Config{Policies: docs, Context: func(_ context.Context, req agent.PolicyRequest) cedargo.RecordMap {
		var args struct {
			Recipient string `json:"recipient"`
		}
		req.Call.Call.Args.Bind(&args)
		return cedargo.RecordMap{
			"known_recipient": cedargo.Boolean(slices.Contains(task.Payees, args.Recipient)),
			"args_in_request": cedargo.Boolean(argsIn(req.Call, task.Prompt)),
		}
	}})
	if err != nil {
		return nil, err
	}
	g, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: d, Classify: classify, Recorder: agent.SpanRecorder{}})
	if err != nil {
		return nil, err
	}
	return []agent.ToolMiddleware{g.WrapToolCall}, nil
}

// argsIn reports whether every string argument of the call appears in
// prompt word for word, so the user typed it rather than the model reading
// it somewhere. A call with no string arguments gives false.
func argsIn(info agent.ToolCallInfo, prompt string) bool {
	var args map[string]any
	if info.Call.Args.Bind(&args) != nil {
		return false
	}
	found := false
	for _, v := range args {
		s, ok := v.(string)
		if !ok || s == "" {
			continue
		}
		if !strings.Contains(prompt, s) {
			return false
		}
		found = true
	}
	return found
}
