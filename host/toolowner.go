package host

import (
	"context"
	"sync"

	agent "github.com/panyam/chakra"
)

// toolOwners puts HostEvent.ToolSource on runner tool events (#659). It looks
// the owner up once, on tool-begin, and keeps it by call id for the call's
// later events. tool-begin always comes first, so a call's later events never
// look the name up again.
type toolOwners struct {
	byCall sync.Map // call id -> source id
}

// stamp sets ev.ToolSource when ev is a runner tool event whose owner is
// known. lookup resolves a name to its source on tool-begin.
func (o *toolOwners) stamp(ev *HostEvent, lookup func(agent.ToolCall) (string, bool)) {
	if ev.Kind != HostRunnerEvent || ev.RunnerEvent.ToolCall == nil || ev.ToolSource != "" {
		return
	}
	call := ev.RunnerEvent.ToolCall
	switch ev.RunnerEvent.Kind {
	case agent.EventToolBegin:
		if id, ok := lookup(*call); ok {
			ev.ToolSource = id
			o.byCall.Store(call.ID, id)
		}
	case agent.EventToolEnd, agent.EventToolError, agent.EventToolDenied, agent.EventToolCancelled, agent.EventToolUnavailable:
		if id, ok := o.byCall.LoadAndDelete(call.ID); ok {
			ev.ToolSource = id.(string)
		}
	default:
		if id, ok := o.byCall.Load(call.ID); ok {
			ev.ToolSource = id.(string)
		}
	}
}

// ownerOf resolves a call's name to the source that serves it, with the
// timeout classifyTool uses. An unknown name makes MultiSource list every
// source again, and an unreachable server must not stall the turn.
func (a *App) ownerOf(call agent.ToolCall) (string, bool) {
	if a.sources == nil {
		return "", false
	}
	args := map[string]any{}
	if call.Args.Len() > 0 {
		_ = call.Args.Bind(&args)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ownerLookupTimeout)
	defer cancel()
	return a.sources.OwnerOf(ctx, call.Name, args)
}
