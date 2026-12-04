package store

import (
	"container/list"
	"context"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// InMemoryMemoryStore is the default MemoryStore: a mutex-guarded map with
// stable insertion ordering, safe for concurrent use. Nothing survives
// process exit. A durable, session-scoped backend is a sibling-module
// follow-up, like the ToolResultStore redis/gorm arc. An optional entry cap
// (WithMaxMemories) evicts the oldest item when exceeded.
type InMemoryMemoryStore struct {
	mu sync.Mutex
	// ns partitions the store by namespace (the request's Namespace; "" is the
	// default scratchpad), so recall never crosses namespaces. maxEntries caps
	// each namespace independently.
	ns         map[string]*nsMemory
	maxEntries int
}

// nsMemory is one namespace's scratchpad. order tracks insertion order so
// listings and the summary are deterministic regardless of CreatedAt tie-breaks
// (front is oldest).
type nsMemory struct {
	items map[string]agent.MemoryItem
	order *list.List
	elems map[string]*list.Element
}

func newNSMemory() *nsMemory {
	return &nsMemory{items: map[string]agent.MemoryItem{}, order: list.New(), elems: map[string]*list.Element{}}
}

// MemoryStoreOption configures an InMemoryMemoryStore.
type MemoryStoreOption func(*InMemoryMemoryStore)

// WithMaxMemories caps the store at n items, evicting the oldest when a Put
// of a new key would exceed n. Zero or negative means unbounded (the
// default).
func WithMaxMemories(n int) MemoryStoreOption {
	return func(s *InMemoryMemoryStore) {
		if n > 0 {
			s.maxEntries = n
		}
	}
}

// NewInMemoryMemoryStore returns an empty in-memory store.
func NewInMemoryMemoryStore(opts ...MemoryStoreOption) *InMemoryMemoryStore {
	s := &InMemoryMemoryStore{ns: map[string]*nsMemory{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

// bucket returns the sub-store for a namespace, creating it on first use. The
// caller holds s.mu.
func (s *InMemoryMemoryStore) bucket(ns string) *nsMemory {
	m := s.ns[ns]
	if m == nil {
		m = newNSMemory()
		s.ns[ns] = m
	}
	return m
}

// PutMemory implements MemoryStore.
func (s *InMemoryMemoryStore) PutMemory(ctx context.Context, req agent.PutMemoryRequest) (agent.PutMemoryResponse, error) {
	item := req.Item
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	if _, exists := m.items[item.Key]; !exists {
		m.elems[item.Key] = m.order.PushBack(item.Key)
		for s.maxEntries > 0 && m.order.Len() > s.maxEntries {
			oldest := m.order.Front()
			key := oldest.Value.(string)
			m.order.Remove(oldest)
			delete(m.elems, key)
			delete(m.items, key)
		}
	}
	m.items[item.Key] = item
	return agent.PutMemoryResponse{}, nil
}

// ListMemories implements MemoryStore. It matches a substring of key or value
// (case-insensitive) and lists oldest first. Each match scores 1, because the
// substring store has no graded relevance. Limit caps the count.
func (s *InMemoryMemoryStore) ListMemories(ctx context.Context, req agent.ListMemoriesRequest) (agent.ListMemoriesResponse, error) {
	q := strings.ToLower(req.Query)
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	var out []agent.ScoredMemory
	for e := m.order.Front(); e != nil; e = e.Next() {
		if req.Limit > 0 && len(out) >= req.Limit {
			break
		}
		item := m.items[e.Value.(string)]
		if q == "" || strings.Contains(strings.ToLower(item.Key), q) || strings.Contains(strings.ToLower(item.Value), q) {
			out = append(out, agent.ScoredMemory{Item: item, Score: 1})
		}
	}
	return agent.ListMemoriesResponse{Items: out}, nil
}

// DeleteMemory implements MemoryStore.
func (s *InMemoryMemoryStore) DeleteMemory(ctx context.Context, req agent.DeleteMemoryRequest) (agent.DeleteMemoryResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	if _, ok := m.items[req.Key]; !ok {
		return agent.DeleteMemoryResponse{Deleted: false}, nil
	}
	delete(m.items, req.Key)
	if e, ok := m.elems[req.Key]; ok {
		m.order.Remove(e)
		delete(m.elems, req.Key)
	}
	return agent.DeleteMemoryResponse{Deleted: true}, nil
}
