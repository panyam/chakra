package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra"
)

// buildWithOffload builds agentchat's App from a config file whose offload
// block is set, plus the given flags.
func buildWithOffload(t *testing.T, flags ...string) *appSetup {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	body := `{"model": {"baseUrl": "http://127.0.0.1:1/v1", "model": "m"}, "offload": {"thresholdBytes": 100}}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	root, v := newRoot()
	if err := root.ParseFlags(append([]string{"--config", cfgPath}, flags...)); err != nil {
		t.Fatal(err)
	}
	setup, err := buildApp(context.Background(), v, nil, nil, &discard{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(setup.close)
	return setup
}

type discard struct{}

func (*discard) Write(p []byte) (int, error) { return len(p), nil }

// #93. Offload set in config.json, with no --offload-threshold, still puts
// results with --session-store's sessions, so a resumed session's stubs
// resolve after a restart.
func TestConfigOffloadUsesTheSessionStoreForBlobs(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		want  string
		flags []string
	}{
		{filepath.Join(dir, "s"), nil},
		{filepath.Join(dir, "blobs"), []string{"--blob-dir", filepath.Join(dir, "blobs")}},
	} {
		setup := buildWithOffload(t, append(c.flags, "--session-store", "sqlite://"+filepath.Join(dir, "s.db"))...)
		k, ok := setup.store.(agent.BlobKeeper)
		if !ok || k.Blobs() == nil {
			t.Fatal("offload from config.json left blobs in memory")
		}
		if _, err := k.Blobs().PutBlob(context.Background(), agent.PutBlobRequest{RunID: "s1", Body: strings.NewReader("payload")}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(c.want, "s1", "blobs")); err != nil {
			t.Error(err)
		}
	}
}
