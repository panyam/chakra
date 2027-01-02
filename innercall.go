package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/panyam/mcpkit/core"
)

var (
	// ErrNoToolCall is CallTool outside a running tool call. The ctx isn't
	// one a Runner gave a tool or a middleware, or that call has returned.
	ErrNoToolCall = errors.New("agent: CallTool needs the context of a running tool call")
	// ErrNotReadOnly is CallTool on a tool without readOnlyHint.
	ErrNotReadOnly = errors.New("agent: CallTool runs read-only tools only")
)

// innerCaller makes calls on behalf of one running tool call.
type innerCaller struct {
	call  func(ctx context.Context, id, name string, args core.RawJSON) (*core.ToolResult, error)
	id    string
	n     atomic.Int64
	ended atomic.Bool
}

type innerCallerKey struct{}

// CallTool calls another of the Runner's tools from inside a tool call. Say a
// tool checks whether a refund is due, and has to read the ticket first. It
// reads it with get_ticket here, so the policy sees the read and the audit has
// a record of it. A client of the tool's own would skip both.
//
// ctx is the one a tool or a middleware got for its call. The inner call runs
// the whole middleware chain, and emits the events of any tool call. Its id is
// the outer call's, a slash and a number, such as "c4/1". The model sees only
// what the outer tool returns, so an inner result never joins the history.
//
// Only a tool with readOnlyHint can be called, and any other gets
// ErrNotReadOnly. The approval gate asks its questions in the order of the
// model's calls, and an inner call has no place in that order. A tool the
// model wasn't offered, such as one that tool search hasn't loaded, works.
//
// A call that the policy refused, or that failed, returns an error with the
// text the model would have read. A result the tool marked as an error comes
// back as a result with IsError, as from ToolSource.Call.
//
// Don't call it from a PolicyDecider. PolicyGate decides one call at a time,
// so the inner call would wait for the decision it is part of.
func CallTool(ctx context.Context, name string, args core.RawJSON) (*core.ToolResult, error) {
	c, _ := ctx.Value(innerCallerKey{}).(*innerCaller)
	if c == nil || c.ended.Load() {
		return nil, ErrNoToolCall
	}
	return c.call(ctx, fmt.Sprintf("%s/%d", c.id, c.n.Add(1)), name, args)
}

// withInnerCalls lets the tool call id make calls of its own through CallTool,
// until the returned func runs. parent, step and tools are the outer call's,
// as callTool takes them.
func (r *Runner) withInnerCalls(ctx, parent context.Context, step int, id string, tools stepTools, emit func(Event)) (context.Context, func()) {
	c := &innerCaller{id: id}
	c.call = func(ctx context.Context, id, name string, args core.RawJSON) (*core.ToolResult, error) {
		if !slices.ContainsFunc(tools.listed, func(d core.ToolDef) bool { return d.Name == name }) {
			return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
		}
		if readOnly, _, _ := toolHints(tools.listed, name); !readOnly {
			return nil, fmt.Errorf("%w: %q", ErrNotReadOnly, name)
		}
		// Settling the outer call's place in the step would let the calls
		// behind it ask before it does.
		ctx = context.WithValue(ctx, stepAskKey{}, (*stepAsk)(nil))
		ctx, end := r.withInnerCalls(ctx, parent, step, id, tools, emit)
		defer end()
		call := ToolCall{ID: id, Name: name, Args: args}
		ctx, span := r.cfg.TracerProvider.StartSpan(ctx, "agent.tool", core.Attribute{Key: "agent.tool.name", Value: name})
		defer span.End()
		var res *core.ToolResult
		keep := func(ev Event) {
			if ev.Kind == EventToolEnd {
				res = ev.ToolResult
			}
			emit(ev)
		}
		keep(Event{Kind: EventToolBegin, Step: step, ToolCall: &call})
		var free string
		var endTurn bool
		var parts []Part
		// Offer everything listed, so tool search doesn't refuse the call.
		all := stepTools{offered: tools.listed, listed: tools.listed}
		if text := r.callTool(ctx, parent, step, call, nil, all, keep, span, &free, &endTurn, &parts); res == nil {
			return nil, errors.New(text)
		}
		return res, nil
	}
	return context.WithValue(ctx, innerCallerKey{}, c), func() { c.ended.Store(true) }
}
