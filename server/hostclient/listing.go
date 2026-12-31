package hostclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/internal/wire"
	"github.com/panyam/mcpkit/core"
)

// ListOptions says which events ListEvents returns.
type ListOptions struct {
	// After is the cursor to start after. Empty starts from the first event.
	After string
	// Kinds keeps only these kinds, and empty keeps all. See
	// host.ListEventsRequest for the names.
	Kinds []string
	// Limit is the most events to return. Zero means 100, and the server
	// returns at most 1000.
	Limit int
}

// EventPage is one page of a session's events.
type EventPage struct {
	Events []host.HostEvent
	// Next continues after this page, as ListOptions.After or
	// EventOptions.After.
	Next string
	// More is true when there may be more events now, also on an empty page.
	More bool
}

// ListEvents returns one page of the session's past events and doesn't follow
// it. A cursor the session can't continue from returns an error that matches
// host.ErrCursorExpired, and the caller starts again with an empty After.
func (s *Session) ListEvents(ctx context.Context, o ListOptions) (EventPage, error) {
	resp, err := s.c.rpc.ListEvents(ctx, connect.NewRequest(&webv1.ListEventsRequest{SessionId: s.id, After: o.After, Kinds: o.Kinds, Limit: int32(min(o.Limit, 1000))}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeOutOfRange {
			err = fmt.Errorf("%w: %w", host.ErrCursorExpired, err)
		}
		return EventPage{}, err
	}
	page := EventPage{Next: resp.Msg.GetNextCursor(), More: resp.Msg.GetMore()}
	for _, f := range resp.Msg.GetFrames() {
		page.Events = append(page.Events, wire.EventFromProto(f))
	}
	return page, nil
}

// ErrNoToolResult means the session has no offloaded result with that ref, or
// the server's store no longer holds it.
var ErrNoToolResult = errors.New("hostclient: no such tool result")

// ToolResult returns the full output of a tool call whose event has only a
// preview. agent.OffloadedRef reads the ref from the event's result.
func (s *Session) ToolResult(ctx context.Context, ref string) (core.ToolResult, error) {
	resp, err := s.c.rpc.GetToolResult(ctx, connect.NewRequest(&webv1.GetToolResultRequest{SessionId: s.id, Ref: ref}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			err = fmt.Errorf("%w: %w", ErrNoToolResult, err)
		}
		return core.ToolResult{}, err
	}
	return wire.ToolResultFromProto(resp.Msg.GetResult()), nil
}

// ErrNoBlob means the session has no file with that hash.
var ErrNoBlob = errors.New("hostclient: no such file")

// BlobURL is the address of one of the session's images or files, for a
// browser. Without a mimeType, or with one that a browser shouldn't show by
// itself, the browser downloads it. A server with an access token refuses a
// browser there, since a link has no token.
func (s *Session) BlobURL(hash, mimeType string) string {
	return strings.TrimRight(s.c.base, "/") + wire.BlobURL(s.id, hash, mimeType)
}

// Blob opens one of the session's images or files. An event has it as
// agent.BlobData in a Data field, and agent.ParseBlobData reads the hash. The
// caller closes the body.
func (s *Session) Blob(ctx context.Context, hash string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.BlobURL(hash, ""), nil)
	if err != nil {
		return nil, err
	}
	if s.c.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.c.token)
	}
	resp, err := s.c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	why, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	err = fmt.Errorf("hostclient: %s: %s", resp.Status, strings.TrimSpace(string(why)))
	if resp.StatusCode == http.StatusNotFound {
		err = fmt.Errorf("%w: %w", ErrNoBlob, err)
	}
	return nil, err
}

// ToolStatus is where a tool call is.
type ToolStatus string

const (
	ToolRunning ToolStatus = "running"
	ToolDone    ToolStatus = "done"
	// ToolFailed is a tool's own error, or a tool whose server was down.
	ToolFailed ToolStatus = "failed"
	// ToolDenied is a call that the user or a policy refused.
	ToolDenied ToolStatus = "denied"
	// ToolCancelled is a call that was stopped, or that never finished
	// because its turn or its server ended first.
	ToolCancelled ToolStatus = "cancelled"
)

// ToolCall is one tool call of the main agent.
type ToolCall struct {
	agent.ToolCall
	Status ToolStatus
	// Result is set once the tool returned. A big result is a preview when
	// the server offloads (agent.OffloadedRef).
	Result *core.ToolResult
	// Reason says why a call was denied, cancelled or failed, when known.
	Reason string
}

// toolKinds are the events ToolCalls needs. A turn's start and end are there
// to find the calls that never finished.
var toolKinds = []string{
	string(agent.EventToolBegin), string(agent.EventToolEnd), string(agent.EventToolError), string(agent.EventToolDenied),
	string(agent.EventToolCancelled), string(agent.EventToolUnavailable), string(agent.EventTurnBegin),
	string(host.HostTurnDone), string(host.HostTurnFailed), string(host.HostTurnCancelled),
}

// ToolCalls returns every tool call the session's main agent has made, in
// order, with its status now. It reads the session's events in pages and
// doesn't follow them. A sub-agent's own calls aren't in it.
func (s *Session) ToolCalls(ctx context.Context) ([]ToolCall, error) {
	var calls []ToolCall
	open := map[string]int{} // call id to its place in calls, while it runs
	o := ListOptions{Kinds: toolKinds, Limit: 1000}
	for {
		page, err := s.ListEvents(ctx, o)
		if err != nil {
			return nil, err
		}
		for _, ev := range page.Events {
			calls = foldTool(calls, open, ev)
		}
		if !page.More {
			return calls, nil
		}
		o.After = page.Next
	}
}

// foldTool applies one event to calls.
func foldTool(calls []ToolCall, open map[string]int, ev host.HostEvent) []ToolCall {
	e := ev.RunnerEvent
	if ev.Kind != host.HostRunnerEvent || e.Kind == agent.EventTurnBegin {
		// A provider can use a call id again in a later turn, so no call
		// stays open past its own.
		for id, i := range open {
			calls[i].Status = ToolCancelled
			delete(open, id)
		}
		return calls
	}
	if e.ToolCall == nil {
		return calls
	}
	i, ok := open[e.ToolCall.ID]
	if !ok {
		i = len(calls)
		calls = append(calls, ToolCall{ToolCall: *e.ToolCall, Status: ToolRunning})
		open[e.ToolCall.ID] = i
	}
	c := &calls[i]
	switch e.Kind {
	case agent.EventToolBegin:
		return calls
	case agent.EventToolEnd:
		c.Status = ToolDone
		if e.ToolResult != nil && e.ToolResult.IsError {
			c.Status = ToolFailed
		}
	case agent.EventToolDenied:
		c.Status = ToolDenied
	case agent.EventToolCancelled:
		c.Status = ToolCancelled
	default:
		c.Status = ToolFailed
	}
	c.Result, c.Reason = e.ToolResult, e.Reason
	if c.Reason == "" {
		c.Reason = e.Error
	}
	delete(open, e.ToolCall.ID)
	return calls
}
