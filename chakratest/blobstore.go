package chakratest

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	agent "github.com/panyam/chakra"
)

// twinA and twinB are contents whose hashes both start with b3de1bbe.
const (
	twinA = "twin 117425"
	twinB = "twin 119165"
)

// CheckBlobStore runs the agent.BlobStore contract against an empty store.
// Each backend calls it from its own tests.
func CheckBlobStore(t *testing.T, s agent.BlobStore) {
	t.Helper()
	ctx := context.Background()
	put := func(t *testing.T, run, body string) string {
		t.Helper()
		resp, err := s.PutBlob(ctx, agent.PutBlobRequest{RunID: run, Body: strings.NewReader(body)})
		if err != nil {
			t.Fatalf("PutBlob: %v", err)
		}
		if want := agent.BlobHash([]byte(body)); resp.Hash != want || resp.Size != int64(len(body)) {
			t.Fatalf("PutBlob = %+v, want hash %s and size %d", resp, want, len(body))
		}
		return resp.Hash
	}
	// get returns a blob's content, and ok=false when the run hasn't got it.
	get := func(t *testing.T, run, hash string) (string, bool) {
		t.Helper()
		resp, err := s.GetBlob(ctx, agent.GetBlobRequest{RunID: run, Hash: hash})
		if err != nil {
			t.Fatalf("GetBlob(%s): %v", run, err)
		}
		if !resp.Found {
			return "", false
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("reading a blob: %v", err)
		}
		if resp.Size != int64(len(b)) {
			t.Errorf("Size = %d, and the body has %d bytes", resp.Size, len(b))
		}
		return string(b), true
	}
	del := func(t *testing.T, run string) {
		t.Helper()
		if _, err := s.DeleteBlobs(ctx, agent.DeleteBlobsRequest{RunID: run}); err != nil {
			t.Fatalf("DeleteBlobs(%s): %v", run, err)
		}
	}

	t.Run("bytes come back unchanged", func(t *testing.T) {
		for _, body := range []string{"\x89PNG\x00\xff\r\n", ""} {
			h := put(t, "bytes", body)
			put(t, "bytes", body)
			if got, ok := get(t, "bytes", h); !ok || got != body {
				t.Errorf("got %q, %v, want %q", got, ok, body)
			}
		}
	})

	t.Run("a run reads only its own blobs", func(t *testing.T) {
		h := put(t, "owner", "private")
		if got, ok := get(t, "stranger", h); ok {
			t.Errorf("another run read %q", got)
		}
	})

	// A store that turns a run id into a path or a key must keep these apart.
	t.Run("run ids don't mix", func(t *testing.T) {
		ids := []string{"a/b", "a", "a_b", "a%2Fb", "../a", "..", ".", "A", "code:1", strings.Repeat("x", 300)}
		for _, id := range ids {
			put(t, id, "of "+id)
		}
		for _, id := range ids {
			for _, other := range ids {
				if _, ok := get(t, id, agent.BlobHash([]byte("of "+other))); ok != (id == other) {
					t.Errorf("run %.20q has the blob of %.20q: %v", id, other, ok)
				}
			}
		}
		del(t, "a")
		if _, ok := get(t, "a/b", agent.BlobHash([]byte("of a/b"))); !ok {
			t.Error("deleting run a removed a blob of run a/b")
		}
	})

	t.Run("find by the start of the hash", func(t *testing.T) {
		h := put(t, "find", "one")
		find := func(run, prefix string) (agent.FindBlobResponse, error) {
			return s.FindBlob(ctx, agent.FindBlobRequest{RunID: run, Prefix: prefix})
		}
		for _, n := range []int{8, 12, 64} {
			if got, err := find("find", h[:len("sha256:")+n]); err != nil || !got.Found || got.Hash != h {
				t.Errorf("FindBlob with %d digits = %+v, %v", n, got, err)
			}
		}
		if got, err := find("stranger", h); err != nil || got.Found {
			t.Errorf("FindBlob in another run = %+v, %v", got, err)
		}
		if got, err := find("find", "sha256:0123456789ab"); err != nil || got.Found {
			t.Errorf("FindBlob of nothing = %+v, %v", got, err)
		}
		// These two contents share their first 8 digits.
		put(t, "twins", twinA)
		put(t, "twins", twinB)
		p := agent.BlobHash([]byte(twinA))[:len("sha256:")+8]
		if _, err := find("twins", p); !errors.Is(err, agent.ErrAmbiguousBlob) {
			t.Errorf("FindBlob with two matches = %v, want ErrAmbiguousBlob", err)
		}
		for _, bad := range []string{"", "sha256:", "sha256:abc", "sha256:../../../x", strings.TrimPrefix(h, "sha256:")} {
			if _, err := find("find", bad); !errors.Is(err, agent.ErrInvalidBlobHash) {
				t.Errorf("FindBlob(%q) = %v, want ErrInvalidBlobHash", bad, err)
			}
		}
	})

	t.Run("a copy outlives the original", func(t *testing.T) {
		h := put(t, "parent", "shared")
		own := put(t, "child", "own")
		for range 2 {
			if _, err := s.CopyBlobs(ctx, agent.CopyBlobsRequest{FromRunID: "parent", ToRunID: "child"}); err != nil {
				t.Fatalf("CopyBlobs: %v", err)
			}
		}
		later := put(t, "child", "later")
		if _, ok := get(t, "parent", later); ok {
			t.Error("the parent got a blob its fork added")
		}
		del(t, "parent")
		if _, ok := get(t, "parent", h); ok {
			t.Error("the deleted run still has its blob")
		}
		for _, want := range []string{h, own, later} {
			if _, ok := get(t, "child", want); !ok {
				t.Errorf("the fork lost %s", want)
			}
		}
	})

	t.Run("a run with no blobs", func(t *testing.T) {
		if _, err := s.CopyBlobs(ctx, agent.CopyBlobsRequest{FromRunID: "none", ToRunID: "none2"}); err != nil {
			t.Errorf("CopyBlobs: %v", err)
		}
		del(t, "none")
	})

	t.Run("a failed read stores nothing", func(t *testing.T) {
		boom := errors.New("boom")
		body := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(boom))
		if _, err := s.PutBlob(ctx, agent.PutBlobRequest{RunID: "failed", Body: body}); !errors.Is(err, boom) {
			t.Errorf("PutBlob = %v, want the reader's error", err)
		}
		if _, ok := get(t, "failed", agent.BlobHash([]byte("half"))); ok {
			t.Error("half of the content was stored")
		}
	})

	t.Run("bad arguments", func(t *testing.T) {
		if _, err := s.PutBlob(ctx, agent.PutBlobRequest{Body: strings.NewReader("x")}); !errors.Is(err, agent.ErrInvalidBlobRun) {
			t.Errorf("PutBlob without a run = %v", err)
		}
		if _, err := s.DeleteBlobs(ctx, agent.DeleteBlobsRequest{}); !errors.Is(err, agent.ErrInvalidBlobRun) {
			t.Errorf("DeleteBlobs without a run = %v", err)
		}
		if _, err := s.CopyBlobs(ctx, agent.CopyBlobsRequest{FromRunID: "a"}); !errors.Is(err, agent.ErrInvalidBlobRun) {
			t.Errorf("CopyBlobs without a target = %v", err)
		}
		for _, h := range []string{"", "sha256:", "sha256:../../etc/passwd", strings.ToUpper(agent.BlobHash(nil)), strings.TrimPrefix(agent.BlobHash(nil), "sha256:")} {
			if _, err := s.GetBlob(ctx, agent.GetBlobRequest{RunID: "a", Hash: h}); !errors.Is(err, agent.ErrInvalidBlobHash) {
				t.Errorf("GetBlob(%q) = %v, want ErrInvalidBlobHash", h, err)
			}
		}
	})
}
