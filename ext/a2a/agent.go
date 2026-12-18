// Package a2a connects chakra to agents that speak the Agent2Agent (A2A)
// protocol, through the official a2a-go v2 SDK.
//
// Agent is the calling direction. It wraps one remote A2A agent as a
// ToolSource, so a parent model delegates to it as it would to a local
// sub-agent. Serve is the other direction, and answers A2A callers with a
// Runner.
package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
	"github.com/panyam/mcpkit/core"
)

// Config configures an Agent. Set URL or Card.
type Config struct {
	// URL is the remote agent's base URL. NewAgent fetches its AgentCard from
	// the well-known path under it.
	URL string

	// Card is the remote agent's AgentCard, for a caller that already has it.
	// It takes precedence over URL.
	Card *spec.AgentCard

	// Name is the tool name the parent model sees. Empty takes the card's name,
	// lowercased, with anything other than letters, digits, '_' and '-'
	// replaced by '_'.
	Name string

	// Description replaces the tool description built from the card's
	// description and skills.
	Description string

	// Timeout bounds one call, from sending the message to a terminal task
	// state. Zero uses 5 minutes. On timeout the task is canceled.
	Timeout time.Duration

	// PollInterval is the wait between task status checks. Zero uses 1 second.
	PollInterval time.Duration

	// MaxDepth caps sub-agent nesting, as AgentSourceConfig.MaxDepth does. The
	// remote agent's own nesting is invisible, so the call counts as one
	// level. Zero uses 3.
	MaxDepth int

	// ClientOptions pass through to a2aclient.NewFromCard, for transports and
	// auth interceptors.
	ClientOptions []a2aclient.FactoryOption
}

// Agent wraps one remote A2A agent as a single tool. Construct it with
// NewAgent. It is safe for concurrent calls.
type Agent struct {
	cfg    Config
	card   *spec.AgentCard
	client *a2aclient.Client
	def    core.ToolDef
}

// callArgs is the tool's input. TaskID answers a remote agent that asked a
// question (input-required) on that task. Empty starts a new task.
type callArgs struct {
	// Task is the message sent to the remote agent.
	Task string `json:"task"`
	// TaskID continues a task that is waiting for input. Leave it empty to start a new task.
	TaskID string `json:"task_id,omitempty"`
}

// NewAgent fetches the AgentCard when Card is nil, builds the client from
// the card's interfaces, and builds the tool definition. It fails when
// neither URL nor Card is set, when the card can't be fetched, and when no
// interface on the card has a transport the client supports.
func NewAgent(ctx context.Context, cfg Config) (*Agent, error) {
	card := cfg.Card
	if card == nil {
		if cfg.URL == "" {
			return nil, fmt.Errorf("a2a: Config needs a URL or a Card")
		}
		var err error
		card, err = agentcard.DefaultResolver.Resolve(ctx, cfg.URL)
		if err != nil {
			return nil, fmt.Errorf("a2a: fetch AgentCard from %s: %w", cfg.URL, err)
		}
	}
	client, err := a2aclient.NewFromCard(ctx, card, cfg.ClientOptions...)
	if err != nil {
		return nil, fmt.Errorf("a2a: client for %q: %w", card.Name, err)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	name := cfg.Name
	if name == "" {
		name = toolName(card.Name)
	}
	if name == "" {
		return nil, fmt.Errorf("a2a: the AgentCard has no name, so Config.Name is required")
	}
	desc := cfg.Description
	if desc == "" {
		desc = describe(card)
	}
	var schema any
	if err := json.Unmarshal(core.GenerateSchema[callArgs](), &schema); err != nil {
		return nil, fmt.Errorf("a2a: tool schema: %w", err)
	}
	return &Agent{
		cfg:    cfg,
		card:   card,
		client: client,
		def:    core.ToolDef{Name: name, Description: desc, InputSchema: schema},
	}, nil
}

// Card returns the AgentCard the Agent was built from.
func (a *Agent) Card() *spec.AgentCard { return a.card }

// Tools returns the one tool that delegates to the remote agent.
func (a *Agent) Tools(context.Context) ([]core.ToolDef, error) {
	return []core.ToolDef{a.def}, nil
}

// toolName turns a card name such as "Currency Agent" into "currency_agent".
func toolName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// describe builds the tool description from the card: its description, a
// note that the agent is remote, and one line per skill.
func describe(card *spec.AgentCard) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(card.Description))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString("A remote agent, reached over A2A. Send it a task in plain language.")
	for _, sk := range card.Skills {
		fmt.Fprintf(&b, "\n- %s: %s", sk.Name, sk.Description)
	}
	return b.String()
}
