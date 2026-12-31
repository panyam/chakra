package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	agent "github.com/panyam/chakra"
)

// FileBlobStore is a BlobStore on disk with one folder per run:
//
//	<dir>/<run id>/blobs/<64 hex digits>
//
// Deleting a run's blobs deletes that folder. A fork gets hard links to the
// files, so it takes no more space, and the files last until the last run
// that has them is deleted. A disk without hard links gets copies.
//
// A run id's lowercase letters, digits and dashes are kept in the folder's
// name. Every other byte is escaped, so an id can't lead outside dir, and two
// ids never share a folder on a disk that ignores case.
type FileBlobStore struct{ dir string }

var _ agent.BlobStore = (*FileBlobStore)(nil)

// NewFileBlobStore returns a store that writes under dir. The first PutBlob
// creates dir. Only its owner can read what the store creates, since a tool
// result can hold anything the user can read.
func NewFileBlobStore(dir string) (*FileBlobStore, error) {
	if dir == "" {
		return nil, errors.New("store: FileBlobStore needs a directory")
	}
	return &FileBlobStore{dir: dir}, nil
}

// maxRunFolder leaves room under the 255 bytes that a file name can have.
const maxRunFolder = 200

// runFolder maps a run id to a folder name. An escape starts with "_" and a
// hex digit, and the name of a long id with "_h", so the two can't be equal.
func runFolder(id string) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "_%02x", c)
		}
	}
	if b.Len() > maxRunFolder {
		sum := sha256.Sum256([]byte(id))
		return "_h" + hex.EncodeToString(sum[:])
	}
	return b.String()
}

func (s *FileBlobStore) blobs(runID string) (string, error) {
	if runID == "" {
		return "", agent.ErrInvalidBlobRun
	}
	return filepath.Join(s.dir, runFolder(runID), "blobs"), nil
}

func blobFile(hash string) string { return strings.TrimPrefix(hash, "sha256:") }

// PutBlob implements agent.BlobStore. It writes a temporary file and renames
// it, so a crash can't leave part of a blob under its hash.
func (s *FileBlobStore) PutBlob(ctx context.Context, req agent.PutBlobRequest) (agent.PutBlobResponse, error) {
	dir, err := s.blobs(req.RunID)
	if err != nil {
		return agent.PutBlobResponse{}, err
	}
	fail := func(err error) (agent.PutBlobResponse, error) {
		return agent.PutBlobResponse{}, fmt.Errorf("store: writing a blob: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	tmp, err := os.CreateTemp(dir, "put-*.tmp")
	if err != nil {
		return fail(err)
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), req.Body)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}
	name := hex.EncodeToString(sum.Sum(nil))
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fail(err)
	}
	return agent.PutBlobResponse{Hash: "sha256:" + name, Size: n}, nil
}

// GetBlob implements agent.BlobStore. Body is an *os.File.
func (s *FileBlobStore) GetBlob(ctx context.Context, req agent.GetBlobRequest) (agent.GetBlobResponse, error) {
	dir, err := s.blobs(req.RunID)
	if err != nil {
		return agent.GetBlobResponse{}, err
	}
	if err := agent.CheckBlobHash(req.Hash); err != nil {
		return agent.GetBlobResponse{}, err
	}
	f, err := os.Open(filepath.Join(dir, blobFile(req.Hash)))
	if errors.Is(err, fs.ErrNotExist) {
		return agent.GetBlobResponse{}, nil
	}
	if err != nil {
		return agent.GetBlobResponse{}, fmt.Errorf("store: opening a blob: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return agent.GetBlobResponse{}, fmt.Errorf("store: opening a blob: %w", err)
	}
	return agent.GetBlobResponse{Body: f, Size: info.Size(), Found: true}, nil
}

// FindBlob implements agent.BlobStore.
func (s *FileBlobStore) FindBlob(ctx context.Context, req agent.FindBlobRequest) (agent.FindBlobResponse, error) {
	dir, err := s.blobs(req.RunID)
	if err != nil {
		return agent.FindBlobResponse{}, err
	}
	if err := agent.CheckBlobPrefix(req.Prefix); err != nil {
		return agent.FindBlobResponse{}, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.FindBlobResponse{}, nil
	}
	if err != nil {
		return agent.FindBlobResponse{}, fmt.Errorf("store: finding a blob: %w", err)
	}
	var out agent.FindBlobResponse
	for _, f := range files {
		hash := "sha256:" + f.Name()
		if !strings.HasPrefix(hash, req.Prefix) || agent.CheckBlobHash(hash) != nil {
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
func (s *FileBlobStore) CopyBlobs(ctx context.Context, req agent.CopyBlobsRequest) (agent.CopyBlobsResponse, error) {
	from, err := s.blobs(req.FromRunID)
	if err != nil {
		return agent.CopyBlobsResponse{}, err
	}
	to, err := s.blobs(req.ToRunID)
	if err != nil {
		return agent.CopyBlobsResponse{}, err
	}
	fail := func(err error) (agent.CopyBlobsResponse, error) {
		return agent.CopyBlobsResponse{}, fmt.Errorf("store: copying blobs: %w", err)
	}
	files, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.CopyBlobsResponse{}, nil
	}
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return fail(err)
	}
	for _, f := range files {
		if agent.CheckBlobHash("sha256:"+f.Name()) != nil {
			continue // a PutBlob in progress
		}
		err := os.Link(filepath.Join(from, f.Name()), filepath.Join(to, f.Name()))
		if err == nil || errors.Is(err, fs.ErrExist) {
			continue
		}
		if err := s.copyFile(ctx, filepath.Join(from, f.Name()), req.ToRunID); err != nil {
			return fail(err)
		}
	}
	return agent.CopyBlobsResponse{}, nil
}

func (s *FileBlobStore) copyFile(ctx context.Context, path, runID string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = s.PutBlob(ctx, agent.PutBlobRequest{RunID: runID, Body: f})
	return err
}

// DeleteBlobs implements agent.BlobStore. It also removes the run's own
// folder when nothing else is in it.
func (s *FileBlobStore) DeleteBlobs(ctx context.Context, req agent.DeleteBlobsRequest) (agent.DeleteBlobsResponse, error) {
	dir, err := s.blobs(req.RunID)
	if err != nil {
		return agent.DeleteBlobsResponse{}, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return agent.DeleteBlobsResponse{}, fmt.Errorf("store: deleting blobs: %w", err)
	}
	_ = os.Remove(filepath.Dir(dir)) // fails, as it should, when other files are there
	return agent.DeleteBlobsResponse{}, nil
}
