package host

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/panyam/mcpkit/core"
)

// DefaultListEventsLimit is a page's size when ListEventsRequest has no
// Limit.
const DefaultListEventsLimit = 100

const (
	// scanPage is how many stored events ListEvents reads at a time.
	scanPage = 500
	// maxScan is how many stored events one call looks at. A filter that
	// matches little would otherwise read a long run in one call.
	maxScan = 5000
)

// ListEventsRequest asks for one page of the session's events.
type ListEventsRequest struct {
	// After is the HostEvent.Cursor to start after. Empty starts from the
	// session's first event.
	After string

	// Kinds keeps only these kinds, and empty keeps all. A kind is a
	// HostEventKind such as "elicit-request", or the kind of one of the main
	// agent's own events such as "tool-begin". A sub-agent's events all have
	// the kind "sub-agent-event". A name that is neither matches nothing.
	Kinds []string

	// Limit is the most events to return. Zero means DefaultListEventsLimit.
	Limit int

	// MaxBytes ends the page before the event that would take its JSON past
	// this size. The first event always fits, so a page makes progress. Zero
	// means no limit.
	MaxBytes int
}

// ListEventsResponse is one page of events.
type ListEventsResponse struct {
	Events []HostEvent

	// Next is the cursor to continue after, with ListEvents or with
	// SubscribeFrom. It is past the events that the filter left out. It
	// equals After when the session has nothing newer.
	Next string

	// More is true when the session may have more matching events now. A page
	// can be empty with More true, because one call only looks at so many
	// events.
	More bool
}

// ListEvents returns a page of the events that Subscribe sends, without
// following the session. Say a script wants every command the agent ran. It
// asks for "tool-begin" and "tool-end", and calls again with Next while More
// is true. Then SubscribeFrom(Next) follows the session, with no event
// repeated or missed.
//
// Which events there are and what they hold follows SubscribeFrom, so stored
// events survive a restart and ephemeral ones don't. A cursor the session
// can't continue from returns ErrCursorExpired.
func (a *App) ListEvents(ctx context.Context, req ListEventsRequest) (ListEventsResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultListEventsLimit
	}
	resp := ListEventsResponse{Next: req.After}
	size := 0
	for scanned := 0; ; {
		plan, err := a.replayPage(ctx, resp.Next)
		if err != nil {
			return ListEventsResponse{}, err
		}
		for ev := range a.replayed(plan) {
			if matchesKind(ev, req.Kinds) {
				if len(resp.Events) == limit {
					resp.More = true
					return resp, nil
				}
				if req.MaxBytes > 0 {
					n := jsonSize(ev)
					if len(resp.Events) > 0 && size+n > req.MaxBytes {
						resp.More = true
						return resp, nil
					}
					size += n
				}
				resp.Events = append(resp.Events, ev)
			}
			resp.Next = ev.Cursor
		}
		if !plan.more {
			return resp, nil
		}
		// The page may end in a record this build doesn't know, which has no
		// event. Move past it too.
		resp.Next = cursor{run: plan.runID, seq: plan.deepBase + len(plan.deep)}.String()
		if scanned += len(plan.deep); scanned >= maxScan {
			resp.More = true
			return resp, nil
		}
	}
}

// replayPage plans the next scanPage stored events after cursor from, and the
// Queue's events when that reaches the end of the stored ones.
func (a *App) replayPage(ctx context.Context, from string) (replay, error) {
	var c *cursor
	if from != "" {
		parsed, err := parseCursor(from)
		if err != nil {
			return replay{}, err
		}
		c = &parsed
	}
	a.events.persistMu.Lock()
	defer a.events.persistMu.Unlock()
	return a.replayPlanLocked(ctx, c, scanPage)
}

func matchesKind(ev HostEvent, kinds []string) bool {
	return len(kinds) == 0 || slices.Contains(kinds, string(ev.Kind)) ||
		ev.Kind == HostRunnerEvent && slices.Contains(kinds, string(ev.RunnerEvent.Kind))
}

func jsonSize(ev HostEvent) int {
	b, err := json.Marshal(ev)
	if err != nil {
		return 0
	}
	return len(b)
}

// ToolResult returns the full result behind an offloaded tool result
// (Config.Offload). The session's events have a preview of it and a ref, such
// as "res:ab12cd34ef56", and agent.OffloadedRef reads the ref from an event.
//
// It looks only in the session's own blobs, so another session's ref is
// Found=false. So is a ref that isn't there, and every ref in a session
// without offloading.
//
// Its images and files are agent.BlobData, as in an event, and Blob opens one.
func (a *App) ToolResult(ctx context.Context, ref string) (result core.ToolResult, found bool, err error) {
	run := a.blobs(ctx)
	if run.RunID == "" {
		return core.ToolResult{}, false, nil
	}
	return run.OffloadedResult(ctx, ref)
}
