package agent

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// defaultMaxHandoffs bounds how many times a Team may transfer control before
// giving up. It is the ping-pong backstop for two agents that keep handing the
// conversation back and forth.
const defaultMaxHandoffs = 8

// ErrMaxHandoffs is returned by Team.Run when the handoff cap is exceeded.
var ErrMaxHandoffs = errors.New("agent: max handoffs exceeded")

// Team runs a set of named agents that transfer control to one another. This
// is handoff. Of the composition modes, only handoff does NOT fit
// agent-as-tool (AgentSource). A sub-agent is called and returns an answer. A
// handoff instead transfers the whole conversation to a specialist and does
// not come back. The active agent runs. If it calls a transfer_to_<name> tool,
// the Team swaps the active agent and continues over the SAME carried-forward
// history. The Runner is unaware of the swap. To the Runner, the transfer is a
// tool that ended its turn with EndTurn, and the Team acts on that call above
// it.
//
// A Team holds agents and transfer tools, so it is model-facing. Under A6 it
// lives here rather than in mcpkit's client/.
type Team struct {
	members     map[string]*teamMember
	order       []string
	start       string
	maxHandoffs int
	onHandoff   func(from, to string)
	onEvent     func(SubAgentEvent)
}

type teamMember struct {
	name   string
	runner *Runner
}

// TeamMember declares one agent in a Team and which other agents it may hand
// off to.
type TeamMember struct {
	// Name identifies the agent and forms its transfer tool (transfer_to_<Name>
	// on any teammate allowed to reach it). Required, unique within the Team.
	Name string

	// Config is the agent's RunnerConfig (provider, instructions, its own
	// tools). The Team merges the transfer tools in; the agent's own Tools are
	// preserved. Required.
	Config RunnerConfig

	// HandoffTo lists the names this agent may transfer to. Each becomes a
	// transfer_to_<name> tool offered only to this agent. Empty means a
	// terminal agent that must answer rather than hand off. Every name must be
	// another member.
	HandoffTo []string
}

// TeamConfig assembles a Team.
type TeamConfig struct {
	// Members are the agents. At least one; Start must name one of them.
	Members []TeamMember

	// Start is the agent that receives the first turn. Required.
	Start string

	// MaxHandoffs caps transfers before Run gives up with ErrMaxHandoffs.
	// Zero uses 8.
	MaxHandoffs int

	// OnHandoff, when set, is called on each transfer (from, to). A surface
	// renders "→ handed off to X" through it.
	OnHandoff func(from, to string)

	// OnEvent, when set, receives every member's events tagged with the active
	// agent's name (SubAgentEvent{Scope: name, Depth: 1, Event}), so a surface
	// can attribute team activity to the agent that produced it without
	// inferring from OnHandoff. For member events it REPLACES the raw emit
	// passed to Run/RunTurn, and the tagged envelope holds the same Event.
	// Leave it nil to use the untagged emit. Mirrors AgentSourceConfig.OnEvent.
	OnEvent func(SubAgentEvent)
}

// NewTeam validates cfg and builds each agent's Runner with its transfer tools
// merged in. It errors on a missing/duplicate member name, an unknown Start,
// or a HandoffTo naming a non-member.
func NewTeam(cfg TeamConfig) (*Team, error) {
	if len(cfg.Members) == 0 {
		return nil, fmt.Errorf("agent: Team needs at least one member")
	}
	names := make(map[string]bool, len(cfg.Members))
	for _, m := range cfg.Members {
		if m.Name == "" {
			return nil, fmt.Errorf("agent: Team member with empty Name")
		}
		if names[m.Name] {
			return nil, fmt.Errorf("agent: Team has duplicate member %q", m.Name)
		}
		names[m.Name] = true
	}
	if !names[cfg.Start] {
		return nil, fmt.Errorf("agent: Team Start %q is not a member", cfg.Start)
	}

	t := &Team{
		members:     make(map[string]*teamMember, len(cfg.Members)),
		start:       cfg.Start,
		maxHandoffs: cfg.MaxHandoffs,
		onHandoff:   cfg.OnHandoff,
		onEvent:     cfg.OnEvent,
	}
	if t.maxHandoffs <= 0 {
		t.maxHandoffs = defaultMaxHandoffs
	}

	for _, m := range cfg.Members {
		mc := m.Config
		if len(m.HandoffTo) > 0 {
			transfers, err := buildTransferSource(m.Name, m.HandoffTo, names)
			if err != nil {
				return nil, err
			}
			if mc.Tools == nil {
				mc.Tools = transfers
			} else {
				multi := NewMultiSource()
				if err := multi.Add("base", mc.Tools); err != nil {
					return nil, fmt.Errorf("agent: Team %q tools: %w", m.Name, err)
				}
				if err := multi.Add("handoff", transfers); err != nil {
					return nil, fmt.Errorf("agent: Team %q handoff tools: %w", m.Name, err)
				}
				mc.Tools = multi
			}
		}
		runner, err := NewRunner(mc)
		if err != nil {
			return nil, fmt.Errorf("agent: Team member %q: %w", m.Name, err)
		}
		t.members[m.Name] = &teamMember{name: m.Name, runner: runner}
		t.order = append(t.order, m.Name)
	}
	return t, nil
}

// buildTransferSource makes the transfer_to_<target> tools for one agent. Each
// records the requested target on the ctx handoff signal and ends the agent's
// turn with EndTurn, so the outgoing agent makes no further model call and
// adds no text to the history the next agent receives (#481). The Team reads
// the signal once the turn returns.
func buildTransferSource(from string, targets []string, members map[string]bool) (*FuncSource, error) {
	fs := NewFuncSource()
	for _, target := range targets {
		if !members[target] {
			return nil, fmt.Errorf("agent: Team member %q hands off to unknown member %q", from, target)
		}
		target := target
		if err := AddFunc(fs, "transfer_to_"+target,
			"Hand off the conversation to the "+target+" agent. Call this to transfer control; do not also answer.",
			func(ctx context.Context, _ struct{}) (string, error) {
				if sig := handoffSignalFrom(ctx); sig != nil {
					sig.set(target)
				}
				return "", EndTurn("Transferring to " + target + ".")
			}); err != nil {
			return nil, err
		}
	}
	return fs, nil
}

// StartAgent returns the member that receives the first turn. A host uses it
// to initialize its persisted active agent before the first RunTurn.
func (t *Team) StartAgent() string { return t.start }

// Run drives a single-shot conversation from the Start agent over one input,
// looping handoffs until an agent answers without transferring (the final
// result) or the cap is hit (ErrMaxHandoffs). It is the convenience wrapper over
// RunTurn for callers that do not thread history or persist the active agent.
func (t *Team) Run(ctx context.Context, input string, emit func(Event)) (*TurnResult, error) {
	result, _, err := t.RunTurn(ctx, []Message{{Role: RoleUser, Text: input}}, "", "", emit)
	return result, err
}

// RunTurn drives one user turn over the carried history. The active agent runs
// first, or Start when active is "". Each transfer swaps the active agent and
// continues over the SAME history. This repeats until an agent answers without
// transferring or the handoff cap is hit (ErrMaxHandoffs). All agents share the
// history, because a handoff transfers context, and each brings its own
// instructions.
//
// It returns the final result and the agent active at the end. The result's
// Messages hold EVERY message appended across all hops this turn, so a caller
// threads them into its own history as one turn. Persist the returned name and
// pass it back as active next turn. Control then remains where it was
// transferred instead of restarting from Start. A handoff transfers control. It
// does not re-route a single turn.
//
// emit receives every agent's events, and OnHandoff marks the transitions. An
// unknown active name is treated as Start, so the caller's persisted value can
// lag a config change without erroring.
//
// turnID gives the turn's messages ids, as TurnRequest.TurnID does. The first
// agent's run uses it as is. The run after the k-th handoff uses
// "<turnID>.h<k+1>", so two agents' messages never share an id. Empty leaves
// messages without ids.
func (t *Team) RunTurn(ctx context.Context, history []Message, turnID, active string, emit func(Event)) (*TurnResult, string, error) {
	if emit == nil {
		emit = func(Event) {}
	}
	sig := &handoffSignal{}
	ctx = withHandoffSignal(ctx, sig)

	current, ok := t.members[active]
	if !ok {
		current = t.members[t.start]
	}
	work := append([]Message(nil), history...)
	var appended []Message
	handoffs := 0
	for {
		// Tag each member's events with the active agent's name when OnEvent is
		// set (the attributed path); else the raw emit.
		memberEmit := emit
		if t.onEvent != nil {
			name := current.name
			memberEmit = func(e Event) { t.onEvent(SubAgentEvent{Scope: name, Depth: 1, Event: e}) }
		}
		hopID := turnID
		if turnID != "" && handoffs > 0 {
			hopID = turnID + ".h" + strconv.Itoa(handoffs+1)
		}
		result, err := current.runner.RunTurn(ctx, TurnRequest{History: work, Emit: memberEmit, TurnID: hopID})
		if err != nil {
			return nil, current.name, err
		}
		work = append(work, result.Messages...)
		appended = append(appended, result.Messages...)

		target := sig.take()
		if target == "" {
			result.Messages = appended
			return result, current.name, nil
		}
		next, ok := t.members[target]
		if !ok {
			// The transfer tools only offer real members, so this is
			// unreachable; treat a stray target as "no transfer".
			result.Messages = appended
			return result, current.name, nil
		}
		if handoffs >= t.maxHandoffs {
			return nil, current.name, fmt.Errorf("%w (%d) starting from %q", ErrMaxHandoffs, t.maxHandoffs, current.name)
		}
		handoffs++
		if t.onHandoff != nil {
			t.onHandoff(current.name, target)
		}
		current = next
	}
}

// ToolDefs exposes the merged tool set each member offers, for inspection
// (which agents can hand off where). Keyed by member name.
func (t *Team) ToolDefs(ctx context.Context) (map[string][]core.ToolDef, error) {
	out := make(map[string][]core.ToolDef, len(t.members))
	for name, m := range t.members {
		if m.runner.cfg.Tools == nil {
			continue
		}
		defs, err := m.runner.cfg.Tools.Tools(ctx)
		if err != nil {
			return nil, err
		}
		out[name] = defs
	}
	return out, nil
}

type handoffKey struct{}

// handoffSignal is the per-Run channel between a transfer tool and the Team
// loop, threaded on ctx so concurrent Team.Run calls never share it.
type handoffSignal struct {
	mu     sync.Mutex
	target string
}

func (h *handoffSignal) set(t string) {
	h.mu.Lock()
	h.target = t
	h.mu.Unlock()
}

// take reads and clears the pending target, so each round starts fresh.
func (h *handoffSignal) take() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.target
	h.target = ""
	return t
}

func withHandoffSignal(ctx context.Context, sig *handoffSignal) context.Context {
	return context.WithValue(ctx, handoffKey{}, sig)
}

func handoffSignalFrom(ctx context.Context) *handoffSignal {
	sig, _ := ctx.Value(handoffKey{}).(*handoffSignal)
	return sig
}
