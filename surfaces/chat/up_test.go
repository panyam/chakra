package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/surfaces/profiles"
)

// profileDir makes a profile folder, and gives its sessions a folder of the
// test's own.
func profileDir(t *testing.T) (dir, state string) {
	t.Helper()
	state = t.TempDir()
	t.Setenv(profiles.FolderEnv, state)
	dir = filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	state, _ = filepath.EvalSymlinks(state)
	return dir, state
}

// A flag and an environment variable win over the profile, and the profile
// wins over a flag's default.
func TestProfilePrecedence(t *testing.T) {
	dir, state := profileDir(t)
	t.Setenv("AGENTCHAT_CHECKPOINT_STORE", "from-env")
	root, v := newRoot()
	if err := root.PersistentFlags().Parse([]string{"--profile", dir, "--session-store", "memory"}); err != nil {
		t.Fatal(err)
	}
	if err := useProfile(v); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"config": filepath.Join(dir, "config.json"), "session-store": "memory", "checkpoint-store": "from-env", "workspace-config": "",
	} {
		if got := v.GetString(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	root, v = newRoot()
	if err := root.PersistentFlags().Parse([]string{"--profile", dir}); err != nil {
		t.Fatal(err)
	}
	if err := useProfile(v); err != nil {
		t.Fatal(err)
	}
	if got, want := v.GetString("session-store"), "sqlite://"+filepath.Join(state, "sessions.db"); got != want {
		t.Errorf("session-store = %q, want %q", got, want)
	}
}

func TestUpSendsTheServerItsOwnFlags(t *testing.T) {
	root, _ := newRoot()
	up, _, err := root.Find([]string{"up"})
	if err != nil {
		t.Fatal(err)
	}
	if err := up.ParseFlags([]string{"--profile", "work", "--workspace", "a,b", "--workspace", "c", "--active=x", "--addr", ":1", "--ui", "plain", "--no-checkpoint"}); err != nil {
		t.Fatal(err)
	}
	got, err := splitUpFlags(up.Flags())
	slices.Sort(got)
	want := []string{"--active=x", "--addr=:1", "--no-checkpoint=true", "--profile=work", "--workspace=a", "--workspace=b", "--workspace=c"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
	root, _ = newRoot()
	up, _, _ = root.Find([]string{"up"})
	if err := up.ParseFlags([]string{"--url", "http://x", "--connect", "http://y"}); err != nil {
		t.Fatal(err)
	}
	if _, err := splitUpFlags(up.Flags()); err == nil || !strings.Contains(err.Error(), "--connect, --url") {
		t.Errorf("flags that up can't use: %v", err)
	}
}

func TestUpAndDownNeedAProfile(t *testing.T) {
	t.Setenv(profiles.FolderEnv, "")
	for _, command := range []string{"up", "down"} {
		root, _ := newRoot()
		root.SetArgs([]string{command})
		root.SilenceErrors = true
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "needs --profile") {
			t.Errorf("%s: %v", command, err)
		}
	}
}
