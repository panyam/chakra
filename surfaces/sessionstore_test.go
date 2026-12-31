package surfaces

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
)

// blobsOf returns st's blobs, or nil when it keeps none.
func blobsOf(st agent.RunStore) agent.BlobStore {
	if k, ok := st.(agent.BlobKeeper); ok {
		return k.Blobs()
	}
	return nil
}

func TestSessionStoreFromSpec(t *testing.T) {
	dir := t.TempDir()
	if s, err := SessionStoreFromSpec("", dir); err != nil || s != nil {
		t.Fatalf(`SessionStoreFromSpec("") = (%v, %v), want (nil, nil)`, s, err)
	}
	if s, err := SessionStoreFromSpec("memory", ""); err != nil || blobsOf(s) == nil {
		t.Fatalf("SessionStoreFromSpec(memory) = (%v, %v), want a store with blobs", s, err)
	}
	for _, bad := range []string{"bogus", "sqlite://", "redis://"} {
		if _, err := SessionStoreFromSpec(bad, dir); err == nil {
			t.Fatalf("SessionStoreFromSpec(%q) succeeded, want error", bad)
		}
	}
	// Connecting is lazy, so this needs no Redis.
	if s, err := SessionStoreFromSpec("redis://localhost:1", ""); err != nil || blobsOf(s) != nil {
		t.Fatalf("redis without a blob dir = (%v, %v), want no blobs", s, err)
	}
	if s, err := SessionStoreFromSpec("redis://localhost:1", dir); err != nil || blobsOf(s) == nil {
		t.Fatalf("redis with a blob dir = (%v, %v), want blobs", s, err)
	}
}

// Each case puts a blob in session s1, looks for its folder, and reads it
// back through a second store over the same spec, as after a restart.
func TestSessionStoreFromSpecBlobFolder(t *testing.T) {
	for _, c := range []struct{ name, db, blobDir, want string }{
		{"beside the database", "sessions.db", "", "sessions"},
		{"a file with no extension", "sessions", "", "sessions-sessions"},
		{"a hidden file", ".sessions", "", ".sessions-sessions"},
		{"a dir of its own", "sessions.db", "elsewhere", "elsewhere"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, root := context.Background(), t.TempDir()
			spec, blobDir := "sqlite://"+filepath.Join(root, c.db), c.blobDir
			if blobDir != "" {
				blobDir = filepath.Join(root, blobDir)
			}
			open := func() agent.BlobStore {
				st, err := SessionStoreFromSpec(spec, blobDir)
				if err != nil {
					t.Fatal(err)
				}
				return blobsOf(st)
			}
			put, err := open().PutBlob(ctx, agent.PutBlobRequest{RunID: "s1", Body: strings.NewReader("payload")})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, c.want, "s1", "blobs")); err != nil {
				t.Error(err)
			}
			got, err := open().GetBlob(ctx, agent.GetBlobRequest{RunID: "s1", Hash: put.Hash})
			if err != nil || !got.Found {
				t.Fatalf("after a reopen = (%+v, %v)", got, err)
			}
			got.Body.Close()
		})
	}
}
