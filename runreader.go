package agent

import (
	"context"
)

// RunReader is the optional half of a RunStore that reads part of a run.
// LoadRun returns every message and every event, and a long session has
// thousands. Say a client reconnects and needs only the last ten events. With
// a RunReader the store reads those ten.
//
// It sits beside RunStore, as RunDeleter does, so a RunStore written before it
// keeps compiling. Call LoadRunInfo, ListRunEvents and ListRunMessages, the
// functions of this package. They use the store's RunReader when it has one,
// and LoadRun when it doesn't.
//
// A position counts a run's entries from its start, so After: 3 begins at the
// fourth. A log only grows at its end, so an entry keeps its position and an
// append between two pages shows up in a later one. An unknown run is
// Found=false, not an error.
type RunReader interface {
	// LoadRunInfo returns the run's header, as ListRuns gives it.
	LoadRunInfo(ctx context.Context, req LoadRunInfoRequest) (LoadRunInfoResponse, error)

	// ListRunEvents returns one page of the run's events, in order.
	ListRunEvents(ctx context.Context, req ListRunEventsRequest) (ListRunEventsResponse, error)

	// ListRunMessages returns one page of the run's messages, in order.
	ListRunMessages(ctx context.Context, req ListRunMessagesRequest) (ListRunMessagesResponse, error)
}

// DefaultRunPageLimit is a page's size when its request has no Limit.
const DefaultRunPageLimit = 500

// LoadRunInfoRequest names the run.
type LoadRunInfoRequest struct {
	RunID string
}

// LoadRunInfoResponse carries the header when Found.
type LoadRunInfoResponse struct {
	Info  RunInfo
	Found bool
}

// ListRunEventsRequest asks for up to Limit events after position After. Zero
// After starts at the run's first event, and zero Limit means
// DefaultRunPageLimit. A store returns as many as Limit asks for when it has
// them, however many that is.
type ListRunEventsRequest struct {
	RunID string
	After int
	Limit int

	// KeepBlobs asks a store that keeps media in blobs (store.WithBlobs) to
	// leave BlobData in the events, and not to read the files. Another store
	// ignores it.
	KeepBlobs bool
}

// ListRunEventsResponse is one page. Pass Next as After to get the page after
// it. More is false when the page reached the end of the log. A start past the
// end is an empty page with Next equal to After. The caller owns the slice.
type ListRunEventsResponse struct {
	Events []Event
	Next   int
	More   bool
	Found  bool
}

// ListRunMessagesRequest asks for a page of messages, by the rules of
// ListRunEventsRequest.
type ListRunMessagesRequest struct {
	RunID string
	After int
	Limit int
}

// ListRunMessagesResponse is one page of messages, by the rules of
// ListRunEventsResponse.
type ListRunMessagesResponse struct {
	Messages []Message
	Next     int
	More     bool
	Found    bool
}

// LoadRunInfo reads a run's header from s. For a store that is no RunReader it
// loads the run, and UpdatedAt is then the last message's time.
func LoadRunInfo(ctx context.Context, s RunStore, req LoadRunInfoRequest) (LoadRunInfoResponse, error) {
	if r, ok := s.(RunReader); ok {
		return r.LoadRunInfo(ctx, req)
	}
	resp, err := s.LoadRun(ctx, LoadRunRequest{RunID: req.RunID})
	if err != nil || !resp.Found {
		return LoadRunInfoResponse{}, err
	}
	run := resp.Run
	info := RunInfo{ID: run.ID, ParentID: run.ParentID, ForkPoint: run.ForkPoint, CreatedAt: run.CreatedAt, UpdatedAt: run.CreatedAt, MessageCount: len(run.Messages), Labels: run.Labels}
	if n := len(run.Messages); n > 0 && !run.Messages[n-1].Timestamp.IsZero() {
		info.UpdatedAt = run.Messages[n-1].Timestamp
	}
	return LoadRunInfoResponse{Info: info, Found: true}, nil
}

// ListRunEvents reads a page of a run's events from s, and loads the whole run
// for a store that is no RunReader.
func ListRunEvents(ctx context.Context, s RunStore, req ListRunEventsRequest) (ListRunEventsResponse, error) {
	if r, ok := s.(RunReader); ok {
		return r.ListRunEvents(ctx, req)
	}
	resp, err := s.LoadRun(ctx, LoadRunRequest{RunID: req.RunID})
	if err != nil || !resp.Found {
		return ListRunEventsResponse{}, err
	}
	page, next, more := RunPage(resp.Run.Events, req.After, req.Limit)
	return ListRunEventsResponse{Events: page, Next: next, More: more, Found: true}, nil
}

// ListRunMessages reads a page of a run's messages from s, and loads the whole
// run for a store that is no RunReader.
func ListRunMessages(ctx context.Context, s RunStore, req ListRunMessagesRequest) (ListRunMessagesResponse, error) {
	if r, ok := s.(RunReader); ok {
		return r.ListRunMessages(ctx, req)
	}
	resp, err := s.LoadRun(ctx, LoadRunRequest{RunID: req.RunID})
	if err != nil || !resp.Found {
		return ListRunMessagesResponse{}, err
	}
	page, next, more := RunPage(resp.Run.Messages, req.After, req.Limit)
	return ListRunMessagesResponse{Messages: page, Next: next, More: more, Found: true}, nil
}

// RunPage cuts one page out of a whole log by the ListRunEventsRequest rules,
// for a store that holds the log in memory. The page shares log's memory, so
// such a store clones it.
func RunPage[T any](log []T, after, limit int) (page []T, next int, more bool) {
	after, limit = RunPageBounds(after, limit)
	if after >= len(log) {
		return nil, after, false
	}
	end := min(len(log), after+min(limit, len(log)))
	return log[after:end:end], end, end < len(log)
}

// RunPageBounds applies the defaults of a page request. Stores share it so the
// rule has one home.
func RunPageBounds(after, limit int) (int, int) {
	if limit <= 0 {
		limit = DefaultRunPageLimit
	}
	return max(after, 0), limit
}
