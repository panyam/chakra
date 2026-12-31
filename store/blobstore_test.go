package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func TestInMemoryBlobStore(t *testing.T) {
	chakratest.CheckBlobStore(t, NewInMemoryBlobStore())
}

func newFileBlobs(t *testing.T) (*FileBlobStore, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	s, err := NewFileBlobStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestFileBlobStore(t *testing.T) {
	s, _ := newFileBlobs(t)
	chakratest.CheckBlobStore(t, s)
}

func TestFileBlobStoreLayout(t *testing.T) {
	ctx := context.Background()
	s, dir := newFileBlobs(t)
	put, err := s.PutBlob(ctx, agent.PutBlobRequest{RunID: "a5ea48", Body: strings.NewReader("log")})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "a5ea48", "blobs", strings.TrimPrefix(put.Hash, "sha256:"))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("others can read the blob: %v", info.Mode())
	}

	if _, err := s.CopyBlobs(ctx, agent.CopyBlobsRequest{FromRunID: "a5ea48", ToRunID: "fork"}); err != nil {
		t.Fatal(err)
	}
	linked, err := os.Stat(filepath.Join(dir, "fork", "blobs", filepath.Base(path)))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(info, linked) {
		t.Error("the fork has a second copy of the file, not a link")
	}

	keep := filepath.Join(dir, "fork", "notes.txt")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"a5ea48", "fork"} {
		if _, err := s.DeleteBlobs(ctx, agent.DeleteBlobsRequest{RunID: run}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "a5ea48")); !os.IsNotExist(err) {
		t.Errorf("the deleted run's folder is still there: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("DeleteBlobs removed a file it didn't write: %v", err)
	}
}

func TestFileBlobStoreLeavesNoPartialFiles(t *testing.T) {
	s, dir := newFileBlobs(t)
	chakratest.CheckBlobStore(t, s)
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".tmp") {
			t.Errorf("left behind: %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
