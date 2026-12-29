package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// InMemoryRunStore is the default RunStore: a mutex-guarded map, useful
// for tests and single-process sessions that only need in-lifetime
// resume/fork. It is safe for concurrent use. Nothing survives process
// exit. Durable deployments swap in a sibling backend behind the same
// interface.
type InMemoryRunStore struct {
	mu   sync.Mutex
	runs map[string]*runEntry
	seq  int
}

// runEntry consolidates one run's state (constraint C2: one entry struct
// instead of parallel same-keyed maps).
type runEntry struct {
	parentID  string
	forkPoint int
	createdAt time.Time
	updatedAt time.Time
	labels    map[string]string
	messages  []agent.Message
	events    []agent.Event
}

var (
	_ agent.RunDeleter = (*InMemoryRunStore)(nil)
	_ agent.RunReader  = (*InMemoryRunStore)(nil)
)

// NewInMemoryRunStore returns an empty in-memory RunStore.
func NewInMemoryRunStore() *InMemoryRunStore {
	return &InMemoryRunStore{runs: map[string]*runEntry{}}
}

// CreateRun implements RunStore. Generated IDs are sequential
// ("run-1", "run-2", ...). They are deterministic on purpose, since an
// in-memory store never shares an ID space across processes.
func (s *InMemoryRunStore) CreateRun(ctx context.Context, req agent.CreateRunRequest) (agent.CreateRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := req.RunID
	if id == "" {
		s.seq++
		id = fmt.Sprintf("run-%d", s.seq)
	} else if _, ok := s.runs[id]; ok {
		return agent.CreateRunResponse{RunID: id, Created: false}, nil
	}
	now := time.Now()
	s.runs[id] = &runEntry{createdAt: now, updatedAt: now, labels: agent.MergeLabels(nil, req.Labels)}
	return agent.CreateRunResponse{RunID: id, Created: true}, nil
}

// AppendMessages implements RunStore, stamping zero Timestamps per the
// AppendMessagesRequest rule.
func (s *InMemoryRunStore) AppendMessages(ctx context.Context, req agent.AppendMessagesRequest) (agent.AppendMessagesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.AppendMessagesResponse{Found: false}, nil
	}
	start := len(e.messages)
	e.messages = append(e.messages, req.Messages...)
	now := time.Now()
	e.updatedAt = now
	for i := start; i < len(e.messages); i++ {
		if e.messages[i].Timestamp.IsZero() {
			e.messages[i].Timestamp = now
		}
	}
	return agent.AppendMessagesResponse{Found: true}, nil
}

// AppendEvents implements RunStore.
func (s *InMemoryRunStore) AppendEvents(ctx context.Context, req agent.AppendEventsRequest) (agent.AppendEventsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.AppendEventsResponse{Found: false}, nil
	}
	e.events = append(e.events, req.Events...)
	return agent.AppendEventsResponse{Found: true}, nil
}

// LoadRun implements RunStore. The returned Run's slices are clones, so
// callers may append to or mutate them freely.
func (s *InMemoryRunStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.LoadRunResponse{}, nil
	}
	return agent.LoadRunResponse{
		Run: agent.Run{
			ID:        req.RunID,
			ParentID:  e.parentID,
			ForkPoint: e.forkPoint,
			CreatedAt: e.createdAt,
			Labels:    maps.Clone(e.labels),
			Messages:  slices.Clone(e.messages),
			Events:    slices.Clone(e.events),
		},
		Found: true,
	}, nil
}

// ListRuns implements RunStore, newest-first. The cursor is a decimal
// offset into the ordered set. That works for an in-memory store, because
// its set is stable within a process.
func (s *InMemoryRunStore) ListRuns(ctx context.Context, req agent.ListRunsRequest) (agent.ListRunsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	infos := make([]agent.RunInfo, 0, len(s.runs))
	for id, e := range s.runs {
		infos = append(infos, e.info(id))
	}
	sort.Slice(infos, func(i, j int) bool {
		if !infos[i].CreatedAt.Equal(infos[j].CreatedAt) {
			return infos[i].CreatedAt.After(infos[j].CreatedAt)
		}
		return infos[i].ID < infos[j].ID
	})

	offset := 0
	if req.Cursor != "" {
		if n, err := strconv.Atoi(req.Cursor); err == nil && n > 0 {
			offset = n
		}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = agent.DefaultListRunsLimit
	}
	if offset >= len(infos) {
		return agent.ListRunsResponse{}, nil
	}
	end := offset + limit
	var next string
	if end < len(infos) {
		next = strconv.Itoa(end)
	} else {
		end = len(infos)
	}
	return agent.ListRunsResponse{Runs: infos[offset:end], NextCursor: next}, nil
}

// ForkRun implements RunStore. The fork gets cloned logs, so parent and
// fork diverge independently after the copy. See ForkRunRequest for the
// AtMessage cut and event-log semantics.
func (s *InMemoryRunStore) ForkRun(ctx context.Context, req agent.ForkRunRequest) (agent.ForkRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.runs[req.RunID]
	if !ok {
		return agent.ForkRunResponse{}, nil
	}
	id := req.NewRunID
	if id == "" {
		s.seq++
		id = fmt.Sprintf("run-%d", s.seq)
	} else if _, exists := s.runs[id]; exists {
		return agent.ForkRunResponse{RunID: id, Found: true, Created: false}, nil
	}
	n := len(src.messages)
	if req.AtMessage > 0 && req.AtMessage < n {
		n = req.AtMessage
	}
	var events []agent.Event
	if n == len(src.messages) {
		events = slices.Clone(src.events)
	}
	now := time.Now()
	s.runs[id] = &runEntry{
		parentID:  req.RunID,
		forkPoint: n,
		createdAt: now,
		updatedAt: now,
		labels:    maps.Clone(src.labels),
		messages:  slices.Clone(src.messages[:n]),
		events:    events,
	}
	return agent.ForkRunResponse{RunID: id, Found: true, Created: true, ForkPoint: n}, nil
}

// SetRunLabels implements RunStore.
func (s *InMemoryRunStore) SetRunLabels(ctx context.Context, req agent.SetRunLabelsRequest) (agent.SetRunLabelsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.SetRunLabelsResponse{}, nil
	}
	e.labels = agent.MergeLabels(e.labels, req.Labels)
	return agent.SetRunLabelsResponse{Found: true}, nil
}

// DeleteRun implements agent.RunDeleter.
func (s *InMemoryRunStore) DeleteRun(ctx context.Context, req agent.DeleteRunRequest) (agent.DeleteRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[req.RunID]; !ok {
		return agent.DeleteRunResponse{}, nil
	}
	delete(s.runs, req.RunID)
	return agent.DeleteRunResponse{Found: true}, nil
}

func (e *runEntry) info(id string) agent.RunInfo {
	return agent.RunInfo{
		ID:           id,
		ParentID:     e.parentID,
		ForkPoint:    e.forkPoint,
		CreatedAt:    e.createdAt,
		UpdatedAt:    e.updatedAt,
		MessageCount: len(e.messages),
		Labels:       maps.Clone(e.labels),
	}
}

// LoadRunInfo implements agent.RunReader.
func (s *InMemoryRunStore) LoadRunInfo(ctx context.Context, req agent.LoadRunInfoRequest) (agent.LoadRunInfoResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.LoadRunInfoResponse{}, nil
	}
	return agent.LoadRunInfoResponse{Info: e.info(req.RunID), Found: true}, nil
}

// ListRunEvents implements agent.RunReader.
func (s *InMemoryRunStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.ListRunEventsResponse{}, nil
	}
	page, next, more := agent.RunPage(e.events, req.After, req.Limit)
	return agent.ListRunEventsResponse{Events: slices.Clone(page), Next: next, More: more, Found: true}, nil
}

// ListRunMessages implements agent.RunReader.
func (s *InMemoryRunStore) ListRunMessages(ctx context.Context, req agent.ListRunMessagesRequest) (agent.ListRunMessagesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.runs[req.RunID]
	if !ok {
		return agent.ListRunMessagesResponse{}, nil
	}
	page, next, more := agent.RunPage(e.messages, req.After, req.Limit)
	return agent.ListRunMessagesResponse{Messages: slices.Clone(page), Next: next, More: more, Found: true}, nil
}
