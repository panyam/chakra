package store

import (
	"context"
	"maps"
	"sync"

	agent "github.com/panyam/chakra"
)

// ScopedRunStore is a view of a RunStore that holds only the runs whose
// labels include every pair of its scope. Picture two signed-in users whose
// sessions share one store. Each user's App runs over a view scoped to
// {owner: <user>}, so /sessions lists only that user's runs and /resume
// can't load the other user's. Build one with Scoped.
//
// A run outside the scope reads as missing. LoadRun, AppendMessages,
// AppendEvents, ForkRun and SetRunLabels report Found=false for it, and
// ListRuns leaves it out. CreateRun and ForkRun stamp the scope onto the new
// run, and SetRunLabels can't change a scope key, so a run never leaves the
// view it was made in. Claiming a RunID that exists outside the scope is
// Created=false, as for any existing run, and the run stays unreadable.
//
// It is safe for concurrent use. It remembers the ids it has seen in scope,
// so an append reads the run's header only the first time.
type ScopedRunStore struct {
	inner agent.RunStore
	scope map[string]string

	mu   sync.Mutex
	seen map[string]bool
}

var (
	_ agent.RunStore   = (*ScopedRunStore)(nil)
	_ agent.RunDeleter = (*ScopedRunStore)(nil)
	_ agent.RunReader  = (*ScopedRunStore)(nil)
	_ agent.BlobKeeper = (*ScopedRunStore)(nil)
)

// Scoped returns a view of inner that holds only the runs labelled with every
// pair in scope. An empty scope returns inner itself, since every run would
// match.
func Scoped(inner agent.RunStore, scope map[string]string) agent.RunStore {
	scope = agent.MergeLabels(nil, scope)
	if len(scope) == 0 {
		return inner
	}
	return &ScopedRunStore{inner: inner, scope: scope, seen: map[string]bool{}}
}

// Scope returns a copy of the labels every run in the view carries.
func (s *ScopedRunStore) Scope() map[string]string { return maps.Clone(s.scope) }

// Blobs implements agent.BlobKeeper with the inner store's blobs. They aren't
// scoped, so check that a run is in the view before you read its blobs.
func (s *ScopedRunStore) Blobs() agent.BlobStore {
	if k, ok := s.inner.(agent.BlobKeeper); ok {
		return k.Blobs()
	}
	return nil
}

func (s *ScopedRunStore) matches(labels map[string]string) bool {
	for k, v := range s.scope {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func (s *ScopedRunStore) remember(id string) {
	s.mu.Lock()
	s.seen[id] = true
	s.mu.Unlock()
}

// inScope reports whether run id exists and is in the view.
func (s *ScopedRunStore) inScope(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	ok := s.seen[id]
	s.mu.Unlock()
	if ok {
		return true, nil
	}
	resp, err := s.LoadRunInfo(ctx, agent.LoadRunInfoRequest{RunID: id})
	return resp.Found, err
}

// CreateRun implements agent.RunStore. The scope overrides any label of the
// same key in req.Labels.
func (s *ScopedRunStore) CreateRun(ctx context.Context, req agent.CreateRunRequest) (agent.CreateRunResponse, error) {
	labels := maps.Clone(req.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, s.scope)
	req.Labels = labels
	resp, err := s.inner.CreateRun(ctx, req)
	if err == nil && resp.Created {
		s.remember(resp.RunID)
	}
	return resp, err
}

// AppendMessages implements agent.RunStore.
func (s *ScopedRunStore) AppendMessages(ctx context.Context, req agent.AppendMessagesRequest) (agent.AppendMessagesResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.AppendMessagesResponse{}, err
	}
	return s.inner.AppendMessages(ctx, req)
}

// AppendEvents implements agent.RunStore.
func (s *ScopedRunStore) AppendEvents(ctx context.Context, req agent.AppendEventsRequest) (agent.AppendEventsResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.AppendEventsResponse{}, err
	}
	return s.inner.AppendEvents(ctx, req)
}

// LoadRun implements agent.RunStore.
func (s *ScopedRunStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	resp, err := s.inner.LoadRun(ctx, req)
	if err != nil || !resp.Found {
		return resp, err
	}
	if !s.matches(resp.Run.Labels) {
		return agent.LoadRunResponse{}, nil
	}
	s.remember(req.RunID)
	return resp, nil
}

// ListRuns implements agent.RunStore. It reads inner pages until it has
// Limit runs in scope or inner runs out. It asks each inner page for only
// the runs it still needs, so a page never holds more than Limit, and the
// cursor it returns is inner's cursor after the last page it read. A store
// where few runs are in scope costs more inner pages per call.
func (s *ScopedRunStore) ListRuns(ctx context.Context, req agent.ListRunsRequest) (agent.ListRunsResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = agent.DefaultListRunsLimit
	}
	var out agent.ListRunsResponse
	cursor := req.Cursor
	for {
		page, err := s.inner.ListRuns(ctx, agent.ListRunsRequest{Cursor: cursor, Limit: limit - len(out.Runs)})
		if err != nil {
			return agent.ListRunsResponse{}, err
		}
		for _, r := range page.Runs {
			if s.matches(r.Labels) {
				out.Runs = append(out.Runs, r)
			}
		}
		cursor = page.NextCursor
		if cursor == "" || len(out.Runs) >= limit {
			out.NextCursor = cursor
			return out, nil
		}
	}
}

// ForkRun implements agent.RunStore. The fork copies the source's labels,
// so it carries the scope too.
func (s *ScopedRunStore) ForkRun(ctx context.Context, req agent.ForkRunRequest) (agent.ForkRunResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.ForkRunResponse{}, err
	}
	resp, err := s.inner.ForkRun(ctx, req)
	if err == nil && resp.Created {
		s.remember(resp.RunID)
	}
	return resp, err
}

// SetRunLabels implements agent.RunStore. A change to a scope key is
// dropped, so a run can't be moved out of the view or into another.
func (s *ScopedRunStore) SetRunLabels(ctx context.Context, req agent.SetRunLabelsRequest) (agent.SetRunLabelsResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.SetRunLabelsResponse{}, err
	}
	change := maps.Clone(req.Labels)
	for k := range s.scope {
		delete(change, k)
	}
	req.Labels = change
	return s.inner.SetRunLabels(ctx, req)
}

// DeleteRun implements agent.RunDeleter for runs in the view. A run outside
// it is Found=false, as if it didn't exist. Over a store that can't delete,
// it returns agent.ErrRunDeleteUnsupported.
func (s *ScopedRunStore) DeleteRun(ctx context.Context, req agent.DeleteRunRequest) (agent.DeleteRunResponse, error) {
	d, ok := s.inner.(agent.RunDeleter)
	if !ok {
		return agent.DeleteRunResponse{}, agent.ErrRunDeleteUnsupported
	}
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.DeleteRunResponse{}, err
	}
	resp, err := d.DeleteRun(ctx, req)
	// The id may come back as another scope's run, so the view stops
	// vouching for it.
	s.mu.Lock()
	delete(s.seen, req.RunID)
	s.mu.Unlock()
	return resp, err
}

// LoadRunInfo implements agent.RunReader. Over a store that is no RunReader it
// loads the run, as the package's functions do.
func (s *ScopedRunStore) LoadRunInfo(ctx context.Context, req agent.LoadRunInfoRequest) (agent.LoadRunInfoResponse, error) {
	resp, err := agent.LoadRunInfo(ctx, s.inner, req)
	if err != nil || !resp.Found || !s.matches(resp.Info.Labels) {
		return agent.LoadRunInfoResponse{}, err
	}
	s.remember(req.RunID)
	return resp, nil
}

// ListRunEvents implements agent.RunReader.
func (s *ScopedRunStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.ListRunEventsResponse{}, err
	}
	return agent.ListRunEvents(ctx, s.inner, req)
}

// ListRunMessages implements agent.RunReader.
func (s *ScopedRunStore) ListRunMessages(ctx context.Context, req agent.ListRunMessagesRequest) (agent.ListRunMessagesResponse, error) {
	if ok, err := s.inScope(ctx, req.RunID); !ok {
		return agent.ListRunMessagesResponse{}, err
	}
	return agent.ListRunMessages(ctx, s.inner, req)
}
