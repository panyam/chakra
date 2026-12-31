package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	agent "github.com/panyam/chakra"
)

// BlobRunStore is a RunStore that keeps the bytes of images, audio and
// embedded files in a BlobStore, and everything else in another RunStore.
// Build one with WithBlobs.
//
// Say a tool returns a screenshot. The turn saves it twice, in the tool-end
// event and in the message for the model. Here each of them holds
// agent.BlobData, and the bytes are in the run's blobs once. Reading the run
// puts the bytes back, so a caller sees what it saved.
//
// A fork gets the source's blobs and a delete removes the run's. A run saved
// with its bytes inline still loads. When a blob is missing, a line of text
// says so in its place, and the rest of the run loads.
type BlobRunStore struct {
	inner agent.RunStore
	blobs agent.BlobStore
}

var (
	_ agent.RunStore   = (*BlobRunStore)(nil)
	_ agent.RunDeleter = (*BlobRunStore)(nil)
	_ agent.RunReader  = (*BlobRunStore)(nil)
	_ agent.BlobKeeper = (*BlobRunStore)(nil)
)

// WithBlobs returns a view of inner that keeps media in blobs. Put it directly
// around the store, and Scoped around it, so every scope's runs use it.
func WithBlobs(inner agent.RunStore, blobs agent.BlobStore) *BlobRunStore {
	return &BlobRunStore{inner: inner, blobs: blobs}
}

// Blobs implements agent.BlobKeeper.
func (s *BlobRunStore) Blobs() agent.BlobStore { return s.blobs }

func (s *BlobRunStore) run(id string) agent.RunBlobs {
	return agent.RunBlobs{Store: s.blobs, RunID: id}
}

// CreateRun implements agent.RunStore.
func (s *BlobRunStore) CreateRun(ctx context.Context, req agent.CreateRunRequest) (agent.CreateRunResponse, error) {
	return s.inner.CreateRun(ctx, req)
}

// dropBlobs removes what an append stored for a run that turned out not to
// exist, such as one deleted a moment before.
func (s *BlobRunStore) dropBlobs(ctx context.Context, runID string) error {
	_, err := s.blobs.DeleteBlobs(ctx, agent.DeleteBlobsRequest{RunID: runID})
	return err
}

// AppendMessages implements agent.RunStore. The blobs are stored before the
// messages that refer to them.
func (s *BlobRunStore) AppendMessages(ctx context.Context, req agent.AppendMessagesRequest) (agent.AppendMessagesResponse, error) {
	msgs, err := s.run(req.RunID).PackMessages(ctx, req.Messages)
	if err != nil {
		return agent.AppendMessagesResponse{}, err
	}
	req.Messages = msgs
	resp, err := s.inner.AppendMessages(ctx, req)
	if err == nil && !resp.Found && req.RunID != "" {
		err = s.dropBlobs(ctx, req.RunID)
	}
	return resp, err
}

// AppendEvents implements agent.RunStore, as AppendMessages does.
func (s *BlobRunStore) AppendEvents(ctx context.Context, req agent.AppendEventsRequest) (agent.AppendEventsResponse, error) {
	events, err := s.run(req.RunID).PackEvents(ctx, req.Events)
	if err != nil {
		return agent.AppendEventsResponse{}, err
	}
	req.Events = events
	resp, err := s.inner.AppendEvents(ctx, req)
	if err == nil && !resp.Found && req.RunID != "" {
		err = s.dropBlobs(ctx, req.RunID)
	}
	return resp, err
}

// LoadRun implements agent.RunStore.
func (s *BlobRunStore) LoadRun(ctx context.Context, req agent.LoadRunRequest) (agent.LoadRunResponse, error) {
	resp, err := s.inner.LoadRun(ctx, req)
	if err != nil || !resp.Found {
		return resp, err
	}
	if resp.Run.Messages, err = s.run(req.RunID).UnpackMessages(ctx, resp.Run.Messages); err != nil {
		return agent.LoadRunResponse{}, err
	}
	if resp.Run.Events, err = s.run(req.RunID).UnpackEvents(ctx, resp.Run.Events); err != nil {
		return agent.LoadRunResponse{}, err
	}
	return resp, nil
}

// newRunID names a fork whose caller left the choice to the store. The blobs
// are copied under it before the inner store sees it.
func newRunID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

// ForkRun implements agent.RunStore. It copies the blobs before it makes the
// run, so a fork that exists has all of them. A fork that fails can leave
// copies behind, and a retry with the same NewRunID uses them.
func (s *BlobRunStore) ForkRun(ctx context.Context, req agent.ForkRunRequest) (agent.ForkRunResponse, error) {
	src, err := agent.LoadRunInfo(ctx, s.inner, agent.LoadRunInfoRequest{RunID: req.RunID})
	if err != nil || !src.Found {
		return agent.ForkRunResponse{}, err
	}
	if req.NewRunID == "" {
		req.NewRunID = newRunID()
	}
	taken, err := agent.LoadRunInfo(ctx, s.inner, agent.LoadRunInfoRequest{RunID: req.NewRunID})
	if err != nil {
		return agent.ForkRunResponse{}, err
	}
	if !taken.Found {
		if _, err := s.blobs.CopyBlobs(ctx, agent.CopyBlobsRequest{FromRunID: req.RunID, ToRunID: req.NewRunID}); err != nil {
			return agent.ForkRunResponse{}, err
		}
	}
	return s.inner.ForkRun(ctx, req)
}

// ListRuns implements agent.RunStore.
func (s *BlobRunStore) ListRuns(ctx context.Context, req agent.ListRunsRequest) (agent.ListRunsResponse, error) {
	return s.inner.ListRuns(ctx, req)
}

// SetRunLabels implements agent.RunStore.
func (s *BlobRunStore) SetRunLabels(ctx context.Context, req agent.SetRunLabelsRequest) (agent.SetRunLabelsResponse, error) {
	return s.inner.SetRunLabels(ctx, req)
}

// DeleteRun implements agent.RunDeleter. The run goes first, so a failure
// can't leave a run whose blobs are gone. Over a store that can't delete, it
// returns agent.ErrRunDeleteUnsupported.
func (s *BlobRunStore) DeleteRun(ctx context.Context, req agent.DeleteRunRequest) (agent.DeleteRunResponse, error) {
	d, ok := s.inner.(agent.RunDeleter)
	if !ok {
		return agent.DeleteRunResponse{}, agent.ErrRunDeleteUnsupported
	}
	resp, err := d.DeleteRun(ctx, req)
	if err != nil || req.RunID == "" {
		return resp, err
	}
	return resp, s.dropBlobs(ctx, req.RunID)
}

// LoadRunInfo implements agent.RunReader.
func (s *BlobRunStore) LoadRunInfo(ctx context.Context, req agent.LoadRunInfoRequest) (agent.LoadRunInfoResponse, error) {
	return agent.LoadRunInfo(ctx, s.inner, req)
}

// ListRunEvents implements agent.RunReader. It reads only the page's blobs.
func (s *BlobRunStore) ListRunEvents(ctx context.Context, req agent.ListRunEventsRequest) (agent.ListRunEventsResponse, error) {
	resp, err := agent.ListRunEvents(ctx, s.inner, req)
	if err != nil || req.KeepBlobs {
		return resp, err
	}
	resp.Events, err = s.run(req.RunID).UnpackEvents(ctx, resp.Events)
	return resp, err
}

// ListRunMessages implements agent.RunReader. It reads only the page's blobs.
func (s *BlobRunStore) ListRunMessages(ctx context.Context, req agent.ListRunMessagesRequest) (agent.ListRunMessagesResponse, error) {
	resp, err := agent.ListRunMessages(ctx, s.inner, req)
	if err != nil {
		return resp, err
	}
	resp.Messages, err = s.run(req.RunID).UnpackMessages(ctx, resp.Messages)
	return resp, err
}
