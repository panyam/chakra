package agent

import (
	"context"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// memResults is a ToolResultStore for this package's own tests. The real
// in-memory store is in package store, which imports this package, so these
// tests can't use it.
type memResults struct {
	mu sync.Mutex
	m  map[string]core.ToolResult
}

func newMemResults() *memResults { return &memResults{m: map[string]core.ToolResult{}} }

func (s *memResults) PutToolResult(_ context.Context, req PutToolResultRequest) (PutToolResultResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[req.Ref] = req.Result
	return PutToolResultResponse{}, nil
}

func (s *memResults) GetToolResult(_ context.Context, req GetToolResultRequest) (GetToolResultResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[req.Ref]
	return GetToolResultResponse{Result: r, Found: ok}, nil
}

func textResult(s string) core.ToolResult {
	return core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
}
