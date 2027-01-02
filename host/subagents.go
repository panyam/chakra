package host

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// signalPolicyFor maps a Config.SignalPolicy string to an agent.SignalPolicy:
// "abort_on_escalate" -> agent.AbortOnEscalate; "" / "inject" / anything else
// -> nil (inject-and-continue, the default).
func signalPolicyFor(name string) agent.SignalPolicy {
	if name == "abort_on_escalate" {
		return agent.AbortOnEscalate
	}
	return nil
}

// preemptGrantFor maps Config.AllowPreempt to a RunnerConfig.PreemptGrant:
// true -> agent.GrantAllPreempts (a preempt may cancel siblings); false ->
// nil (a preempt is advisory only, the safe default). A config knob is
// deliberately coarse (trust all or none); a per-child grant is a code-level
// PreemptGrant predicate.
func preemptGrantFor(allow bool) func(agent.Signal) bool {
	if allow {
		return agent.GrantAllPreempts
	}
	return nil
}

// registerSubAgents builds each configured persona as an agent.AgentSource and
// adds it to the aggregate, so the main agent delegates to it as a tool. Each
// persona runs a child Runner on the SHARED provider, with its own
// instructions. The child sees a FilterSource-narrowed view of serverTools.
// That view has server tools only, never the meta-tools or a sibling persona.
// The child's event stream is forwarded to the host observers as a
// HostSubAgentEvent for nested rendering.
//
// Personas are built over serverTools, NOT the main aggregate `multi`. So a
// child deliberately gets no working memory, because the MemorySource is
// registered on `multi`. It gets no ambient parent state either. Issue 1151
// decided this. A sub-agent's location is not guaranteed, so shared parent
// memory would assume co-location, and A2 wire-serializability forbids that.
// Parent-to-child is params plus injection only. A child that needs memory
// owns its own through its Runner's config. It never gets a
// WithMemoryNamespaceFunc(a.session.currentRunID) into the parent's namespace.
// Guarded by TestSubAgentCannotReachParentMemory.
func (a *App) registerSubAgents(multi, serverTools *agent.MultiSource, provider agent.Provider, tp core.TracerProvider, mp core.MeterProvider) error {
	for _, sub := range a.cfg.SubAgents {
		var src agent.ToolSource
		var err error
		if sub.Async {
			src, err = a.buildAsyncPersonaSource(sub, serverTools, provider, tp, mp)
		} else {
			src, err = a.buildPersonaSource(sub, serverTools, provider, tp, mp)
		}
		if err != nil {
			return err
		}
		if err := multi.Add("subagent:"+sub.Name, src); err != nil {
			return err
		}
	}
	return nil
}

// buildAsyncPersonaSource builds an async (Task-form) persona as an
// agent.AsyncAgentSource. Its delegate tool acks immediately and runs the child
// in the background. onAsyncComplete injects the child's result on a later turn.
// The child is a persona like any other (serverTools-only, memory-free per A7).
func (a *App) buildAsyncPersonaSource(sub SubAgentConfig, serverTools *agent.MultiSource, provider agent.Provider, tp core.TracerProvider, mp core.MeterProvider) (*agent.AsyncAgentSource, error) {
	child, err := agent.NewRunner(a.personaRunnerConfig(sub, serverTools, provider, tp, mp))
	if err != nil {
		return nil, err
	}
	return agent.NewAsyncAgentSource(agent.AsyncAgentSourceConfig{
		Name:        sub.Name,
		Description: sub.Description,
		Runner:      child,
		MaxDepth:    sub.MaxDepth,
		InputSchema: core.NewRawJSON(sub.InputSchema),
		OnEvent:     a.subAgentEvents(a.personaOwner(serverTools)),
		OnComplete:  a.onAsyncComplete,
	})
}

// onAsyncComplete delivers a finished async sub-agent's result back into the
// conversation, as a subagent.completed event. The next turn reads it, or a
// trigger starts one for it. Then it notifies the surface. It runs on the
// child's goroutine. It calls receive and not Deliver, so the result is in the
// inbox by the time the surface hears of it.
func (a *App) onAsyncComplete(name string, result *agent.TurnResult, err error) {
	payload := map[string]any{"subAgent": name, "status": "completed"}
	switch {
	case err != nil:
		payload["status"] = "failed"
		payload["error"] = err.Error()
	case result != nil:
		payload["result"] = result.Text
	}
	raw, _ := json.Marshal(payload)
	ev := agent.IncomingEvent{
		Server: name,
		Name:   eventSubAgentCompleted,
		ID:     name,
		Time:   time.Now(),
		Data:   core.NewRawJSON(raw),
	}
	a.receive(ev)
	a.emit(HostEvent{Kind: HostMessage, Message: fmt.Sprintf("sub-agent %q finished; its result will be in context on your next turn", name)})
}

// buildPersonaSource constructs one persona as an agent.AgentSource. The
// persona is a child Runner on the SHARED provider over a serverTools-only view
// (Allow-narrowed), with its own instructions. It forwards its events as
// HostSubAgentEvent. registerSubAgents and registerFanOut both call it, so the
// two build personas identically. That includes the serverTools-only rule,
// which keeps a child memory-free (A7).
func (a *App) buildPersonaSource(sub SubAgentConfig, serverTools *agent.MultiSource, provider agent.Provider, tp core.TracerProvider, mp core.MeterProvider) (*agent.AgentSource, error) {
	child, err := agent.NewRunner(a.personaRunnerConfig(sub, serverTools, provider, tp, mp))
	if err != nil {
		return nil, err
	}

	return agent.NewAgentSource(agent.AgentSourceConfig{
		Name:        sub.Name,
		Description: sub.Description,
		Runner:      child,
		MaxDepth:    sub.MaxDepth,
		InputSchema: core.NewRawJSON(sub.InputSchema),
		OnEvent:     a.subAgentEvents(a.personaOwner(serverTools)),
	})
}

// personaRunnerConfig builds the RunnerConfig shared by every persona shape
// (sub-agent, fan-out member, team member). The child runs on the SHARED
// provider over a serverTools-only view (Allow-narrowed), with its own
// instructions. The serverTools-only rule keeps a child memory-free (A7).
// Team needs the RunnerConfig because it builds the Runner itself and merges
// in handoff tools. The others wrap it in an AgentSource.
func (a *App) personaRunnerConfig(sub SubAgentConfig, serverTools *agent.MultiSource, provider agent.Provider, tp core.TracerProvider, mp core.MeterProvider) agent.RunnerConfig {
	var tools agent.ToolSource = serverTools
	if len(sub.Allow) > 0 {
		allow := make(map[string]bool, len(sub.Allow))
		for _, name := range sub.Allow {
			allow[name] = true
		}
		tools = agent.NewFilterSource(serverTools, func(d core.ToolDef) bool { return allow[d.Name] })
	}
	// A signalling persona gets the signal_parent control tool alongside its
	// (filtered) server tools. It is a control channel, not ambient parent state,
	// so it does not violate A7 (memory-free personas).
	if sub.CanSignal && !sub.Async {
		agg := agent.NewMultiSource()
		_ = agg.Add("persona-tools", tools)
		_ = agg.Add("signal", agent.NewSignalSource())
		tools = agg
	}
	return agent.RunnerConfig{
		Provider:       provider,
		Tools:          tools,
		Instructions:   sub.Instructions,
		MaxSteps:       childMaxSteps(a.cfg),
		TracerProvider: tp,
		MeterProvider:  mp,
		ResponseSchema: core.NewRawJSON(sub.ResponseSchema),
	}
}

// registerFanOut builds each configured fan-out group as an agent.FanOutSource
// and adds it to the aggregate as a single tool. The members are personas built
// like sub-agents, so they are serverTools-only and memory-free per A7. The
// main agent calls the tool once to broadcast a task to every member
// concurrently and get one aggregated result. Members are NOT also exposed as
// individual delegate tools, so the group is self-contained.
func (a *App) registerFanOut(multi, serverTools *agent.MultiSource, provider agent.Provider, tp core.TracerProvider, mp core.MeterProvider) error {
	for _, group := range a.cfg.FanOut {
		members := make([]*agent.AgentSource, 0, len(group.Members))
		for _, sub := range group.Members {
			src, err := a.buildPersonaSource(sub, serverTools, provider, tp, mp)
			if err != nil {
				return err
			}
			members = append(members, src)
		}
		fo, err := agent.NewFanOutSource(agent.FanOutConfig{
			Name:        group.Name,
			Description: group.Description,
			Members:     members,
		})
		if err != nil {
			return err
		}
		if err := multi.Add("fanout:"+group.Name, fo); err != nil {
			return err
		}
	}
	return nil
}

// UnattendedMaxSteps caps a turn that nobody watches, such as a sub-agent's or
// one of agentchat exec's, when the config sets no limit for it. The coding
// exercise's biggest task took up to 248 steps (#695).
const UnattendedMaxSteps = 250

// childMaxSteps is the step cap for a sub-agent of an App with cfg. It has one
// even when the main agent doesn't, since a background child outlives the turn
// that a user can cancel.
func childMaxSteps(cfg *Config) int {
	if cfg.MaxSteps < 0 {
		return UnattendedMaxSteps
	}
	return cfg.MaxSteps
}
