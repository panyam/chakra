package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/surfaces"
)

func savedConfig(url string) string {
	return fmt.Sprintf(`{"connections": {"active": "m", "connections": {"m": {"baseUrl": %q, "model": "m", "apiKeyEnv": "SAVED_REQUEST_TEST_KEY"}}}}`, url)
}

func sentTo(url string) []string {
	bodiesMu.Lock()
	defer bodiesMu.Unlock()
	return slices.Clone(modelBodies[url])
}

// A replay is only worth reading if the unchanged request is the one the
// model got, byte for byte.
func TestASavedRequestGoesOutTheSameWhenSentAgain(t *testing.T) {
	t.Setenv("SAVED_REQUEST_TEST_KEY", "sk-secret")
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := fakeModel(t, modelReply{tool: "read_file", toolArgs: `{"path":"a.txt"}`}, modelReply{text: "done"}, modelReply{text: "x"}, modelReply{text: "x"})
	dir := filepath.Join(t.TempDir(), "requests")
	config := savedConfig(srv.URL)
	if _, stderr, code := runExecConfig(t, config, "", "--approve", "allow", "--workspace", ws, "--save-requests", dir, "-p", "go"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	sent := sentTo(srv.URL)
	saved, err := surfaces.LoadSavedRequests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 2 || len(sent) != 2 {
		t.Fatalf("saved %d requests and sent %d, want 2 each", len(saved), len(sent))
	}

	profile := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(profile, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	model, err := surfaces.LiveModel(profile, "m")
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range saved {
		st, err := model.Provider.Stream(context.Background(), r.Request)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
		if got := sentTo(srv.URL)[2+i]; got != sent[i] {
			t.Errorf("request %d went out as\n%s\nand first as\n%s", r.N, got, sent[i])
		}
	}

	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "sk-secret") {
			t.Errorf("%s has the API key", f)
		}
		if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, want 0600", f, st.Mode().Perm())
		}
	}
}

func TestSaveRequestsRefusesWhatItCantDo(t *testing.T) {
	srv := fakeModel(t, modelReply{text: "done"})
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "0001.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runExecConfig(t, savedConfig(srv.URL), "", "--approve", "allow", "--save-requests", full, "-p", "go"); code != exitUsage {
		t.Errorf("a directory with requests: exit %d, %s", code, stderr)
	}
	if _, stderr, code := runExecCmd(t, srv, "", "--approve", "allow", "--save-requests", t.TempDir(), "-p", "go"); code != exitStartFailed {
		t.Errorf("a config without connections: exit %d, %s", code, stderr)
	}
	if n := len(sentTo(srv.URL)); n != 0 {
		t.Errorf("%d requests went out, want none", n)
	}
}
