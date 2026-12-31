package store

import (
	"bytes"
	"context"
	"io"
	"maps"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
)

// InMemoryBlobStore is a BlobStore for tests and for sessions that aren't
// saved. Its blobs go when the process exits.
type InMemoryBlobStore struct {
	mu   sync.Mutex
	runs map[string]map[string][]byte
}

var _ agent.BlobStore = (*InMemoryBlobStore)(nil)

// NewInMemoryBlobStore returns an empty store.
func NewInMemoryBlobStore() *InMemoryBlobStore {
	return &InMemoryBlobStore{runs: map[string]map[string][]byte{}}
}

// PutBlob implements agent.BlobStore.
func (s *InMemoryBlobStore) PutBlob(ctx context.Context, req agent.PutBlobRequest) (agent.PutBlobResponse, error) {
	if req.RunID == "" {
		return agent.PutBlobResponse{}, agent.ErrInvalidBlobRun
	}
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return agent.PutBlobResponse{}, err
	}
	hash := agent.BlobHash(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[req.RunID] == nil {
		s.runs[req.RunID] = map[string][]byte{}
	}
	s.runs[req.RunID][hash] = b
	return agent.PutBlobResponse{Hash: hash, Size: int64(len(b))}, nil
}

type seekBody struct{ *bytes.Reader }

func (seekBody) Close() error { return nil }

// GetBlob implements agent.BlobStore. Body is an io.Seeker.
func (s *InMemoryBlobStore) GetBlob(ctx context.Context, req agent.GetBlobRequest) (agent.GetBlobResponse, error) {
	if req.RunID == "" {
		return agent.GetBlobResponse{}, agent.ErrInvalidBlobRun
	}
	if err := agent.CheckBlobHash(req.Hash); err != nil {
		return agent.GetBlobResponse{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.runs[req.RunID][req.Hash]
	if !ok {
		return agent.GetBlobResponse{}, nil
	}
	return agent.GetBlobResponse{Body: seekBody{bytes.NewReader(b)}, Size: int64(len(b)), Found: true}, nil
}

// FindBlob implements agent.BlobStore.
func (s *InMemoryBlobStore) FindBlob(ctx context.Context, req agent.FindBlobRequest) (agent.FindBlobResponse, error) {
	if req.RunID == "" {
		return agent.FindBlobResponse{}, agent.ErrInvalidBlobRun
	}
	if err := agent.CheckBlobPrefix(req.Prefix); err != nil {
		return agent.FindBlobResponse{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out agent.FindBlobResponse
	for hash := range s.runs[req.RunID] {
		if !strings.HasPrefix(hash, req.Prefix) {
			continue
		}
		if out.Found {
			return agent.FindBlobResponse{}, agent.ErrAmbiguousBlob
		}
		out = agent.FindBlobResponse{Hash: hash, Found: true}
	}
	return out, nil
}

// CopyBlobs implements agent.BlobStore.
func (s *InMemoryBlobStore) CopyBlobs(ctx context.Context, req agent.CopyBlobsRequest) (agent.CopyBlobsResponse, error) {
	if req.FromRunID == "" || req.ToRunID == "" {
		return agent.CopyBlobsResponse{}, agent.ErrInvalidBlobRun
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.runs[req.FromRunID]
	if len(from) == 0 {
		return agent.CopyBlobsResponse{}, nil
	}
	if s.runs[req.ToRunID] == nil {
		s.runs[req.ToRunID] = map[string][]byte{}
	}
	maps.Copy(s.runs[req.ToRunID], from)
	return agent.CopyBlobsResponse{}, nil
}

// DeleteBlobs implements agent.BlobStore.
func (s *InMemoryBlobStore) DeleteBlobs(ctx context.Context, req agent.DeleteBlobsRequest) (agent.DeleteBlobsResponse, error) {
	if req.RunID == "" {
		return agent.DeleteBlobsResponse{}, agent.ErrInvalidBlobRun
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runs, req.RunID)
	return agent.DeleteBlobsResponse{}, nil
}
