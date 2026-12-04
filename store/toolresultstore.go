package store

import (
	"container/list"
	"context"
	"sync"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// InMemoryToolResultStore is the default ToolResultStore. It is a
// mutex-guarded map and is safe for concurrent use. Nothing survives
// process exit, so durable deployments swap in a sibling backend behind
// the same interface. WithMaxToolResults sets an optional entry cap.
// Past the cap, the store evicts the least-recently-stored ref. The
// graceful read contract makes that eviction safe. Default is unbounded.
type InMemoryToolResultStore struct {
	mu      sync.Mutex
	results map[string]core.ToolResult
	// order tracks insertion order for the LRU cap, and front is oldest.
	// It is nil when maxEntries == 0, which means unbounded with no
	// bookkeeping.
	order      *list.List
	elems      map[string]*list.Element
	maxEntries int
}

// ToolResultStoreOption configures an InMemoryToolResultStore.
type ToolResultStoreOption func(*InMemoryToolResultStore)

// WithMaxToolResults caps the store at n stored results, evicting the
// oldest when a Put would exceed n. Zero or negative means unbounded,
// which is the default. Eviction is safe, because read_tool_result turns
// an unknown ref into a "no longer available" answer, not an error.
func WithMaxToolResults(n int) ToolResultStoreOption {
	return func(s *InMemoryToolResultStore) {
		if n > 0 {
			s.maxEntries = n
			s.order = list.New()
			s.elems = map[string]*list.Element{}
		}
	}
}

// NewInMemoryToolResultStore returns an empty in-memory store.
func NewInMemoryToolResultStore(opts ...ToolResultStoreOption) *InMemoryToolResultStore {
	s := &InMemoryToolResultStore{results: map[string]core.ToolResult{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

// PutToolResult implements ToolResultStore.
func (s *InMemoryToolResultStore) PutToolResult(ctx context.Context, req agent.PutToolResultRequest) (agent.PutToolResultResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.results[req.Ref]; !exists && s.order != nil {
		s.elems[req.Ref] = s.order.PushBack(req.Ref)
		for s.order.Len() > s.maxEntries {
			oldest := s.order.Front()
			ref := oldest.Value.(string)
			s.order.Remove(oldest)
			delete(s.elems, ref)
			delete(s.results, ref)
		}
	}
	s.results[req.Ref] = req.Result
	return agent.PutToolResultResponse{}, nil
}

// GetToolResult implements ToolResultStore.
func (s *InMemoryToolResultStore) GetToolResult(ctx context.Context, req agent.GetToolResultRequest) (agent.GetToolResultResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, ok := s.results[req.Ref]
	if !ok {
		return agent.GetToolResultResponse{}, nil
	}
	return agent.GetToolResultResponse{Result: res, Found: true}, nil
}
