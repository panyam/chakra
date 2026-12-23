package host

import (
	"context"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
)

// toolOwners puts HostEvent.ToolSource on tool events (#659, #661). It looks
// the owner up once, on tool-begin, and keeps it by scope and call id for the
// call's later events. tool-begin always comes first, so a call's later events
// never look the name up again. The scope is empty for the main agent and the
// sub-agent path for a child. A child numbers its calls from c1 too, so the
// call id alone could pick up the main agent's owner.
type toolOwners struct {
	byCall sync.Map // ownerKey -> source id
}

type ownerKey struct{ scope, call string }

// ownerLookup resolves a call to the id of the source that serves it.
type ownerLookup func(agent.ToolCall) (string, bool)

// stamp sets ev.ToolSource when ev is a tool event whose owner is known: a
// HostRunnerEvent or a HostSubAgentEvent with a ToolCall. lookup resolves a
// name to its source on tool-begin.
func (o *toolOwners) stamp(ev *HostEvent, lookup ownerLookup) {
	if ev.ToolSource != "" {
		return
	}
	var key ownerKey
	var e agent.Event
	switch ev.Kind {
	case HostRunnerEvent:
		e = ev.RunnerEvent
	case HostSubAgentEvent:
		key.scope, e = ev.SubAgent.Scope, ev.SubAgent.Event
	default:
		return
	}
	if e.ToolCall == nil {
		return
	}
	key.call = e.ToolCall.ID
	switch e.Kind {
	case agent.EventToolBegin:
		if id, ok := lookup(*e.ToolCall); ok {
			ev.ToolSource = id
			o.byCall.Store(key, id)
		}
	case agent.EventToolEnd, agent.EventToolError, agent.EventToolDenied, agent.EventToolCancelled, agent.EventToolUnavailable:
		if id, ok := o.byCall.LoadAndDelete(key); ok {
			ev.ToolSource = id.(string)
		}
	default:
		if id, ok := o.byCall.Load(key); ok {
			ev.ToolSource = id.(string)
		}
	}
}

// subAgentEvents returns an OnEvent callback for a child agent. It emits each
// event as a HostSubAgentEvent, with ToolSource resolved by lookup. Each kind
// of child gets its own lookup, because each one calls tools from its own
// view: a persona from the server tools, an extension's child from the main
// aggregate, a server's agent from that server alone.
func (a *App) subAgentEvents(lookup ownerLookup) func(agent.SubAgentEvent) {
	return func(e agent.SubAgentEvent) { a.emitSubAgent(e, lookup, false) }
}

// emitSubAgent emits a child's event with its tool call's source resolved by
// lookup. persist says the RunStore gets the child's runner event too, which
// only a team member's events do.
func (a *App) emitSubAgent(e agent.SubAgentEvent, lookup ownerLookup, persist bool) {
	ev := HostEvent{Kind: HostSubAgentEvent, SubAgent: e, persist: persist}
	a.owners.stamp(&ev, lookup)
	a.emit(ev)
}

// personaOwner resolves a persona's call against the server tools. A
// persona's control tools, signal_parent and a team member's
// transfer_to_<name>, belong to no server, so they resolve to nothing without
// a lookup. A lookup that misses lists every source again.
func (a *App) personaOwner(serverTools *agent.MultiSource) ownerLookup {
	return func(call agent.ToolCall) (string, bool) {
		if call.Name == agent.SignalParentToolName || strings.HasPrefix(call.Name, "transfer_to_") {
			return "", false
		}
		return ownerIn(serverTools, call)
	}
}

// fixedOwner resolves every call to id. A server's advertised agent calls
// only that server's tools.
func fixedOwner(id string) ownerLookup {
	return func(agent.ToolCall) (string, bool) { return id, true }
}

// ownerOf resolves a main-agent call against the main aggregate.
func (a *App) ownerOf(call agent.ToolCall) (string, bool) {
	return ownerIn(a.sources, call)
}

// ownerIn resolves a call's name to the source in src that serves it, with
// the timeout classifyTool uses. An unknown name makes MultiSource list every
// source again, and an unreachable server must not stall the turn.
func ownerIn(src *agent.MultiSource, call agent.ToolCall) (string, bool) {
	if src == nil {
		return "", false
	}
	args := map[string]any{}
	if call.Args.Len() > 0 {
		_ = call.Args.Bind(&args)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ownerLookupTimeout)
	defer cancel()
	return src.OwnerOf(ctx, call.Name, args)
}
