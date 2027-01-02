package agent

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// memBlobs is a one-run BlobStore for this package's own tests. The real
// in-memory store is in package store, which imports this package, so these
// tests can't use it.
type memBlobs struct {
	BlobStore
	mu sync.Mutex
	m  map[string][]byte
}

func newMemBlobs() *memBlobs { return &memBlobs{m: map[string][]byte{}} }

func (s *memBlobs) run(context.Context) RunBlobs { return RunBlobs{Store: s, RunID: "r"} }

func (s *memBlobs) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

func (s *memBlobs) PutBlob(_ context.Context, req PutBlobRequest) (PutBlobResponse, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return PutBlobResponse{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := BlobHash(b)
	s.m[h] = b
	return PutBlobResponse{Hash: h, Size: int64(len(b))}, nil
}

func (s *memBlobs) GetBlob(_ context.Context, req GetBlobRequest) (GetBlobResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[req.Hash]
	return GetBlobResponse{Body: memBody{bytes.NewReader(b)}, Size: int64(len(b)), Found: ok}, nil
}

func (s *memBlobs) FindBlob(_ context.Context, req FindBlobRequest) (FindBlobResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for h := range s.m {
		if strings.HasPrefix(h, req.Prefix) {
			return FindBlobResponse{Hash: h, Found: true}, nil
		}
	}
	return FindBlobResponse{}, nil
}

func textResult(s string) core.ToolResult {
	return core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
}

// memBody seeks, as the real stores' blobs do.
type memBody struct{ *bytes.Reader }

func (memBody) Close() error { return nil }
