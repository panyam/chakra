package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/store"
	"github.com/panyam/chakra/surfaces/internal/surfacestest"
	"github.com/panyam/chakra/surfaces/presets"
	web "github.com/panyam/chakra/surfaces/web"
)

// One server on one config runs a session that can edit beside a reviewer that
// can't, as chat and as a coding session (#811).
func TestSessionsOfOneServerHaveTheirOwnPresets(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	f := surfacestest.NewFixture(t)
	// A connection with edit tools of its own must not bring them back.
	b, err := os.ReadFile(f.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.ConfigPath(), bytes.Replace(b, []byte(`"model": "model-one"`), []byte(`"model": "model-one", "editTools": ["edit_ranges"]`), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", f.Root, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	opts := appOptions{
		configPath: f.ConfigPath(), workspace: []string{f.Root}, workspaceConfig: f.WorkspacePath(),
		checkpointStore: t.TempDir(), preset: presets.Coding,
	}
	mgr := newSessionManager(&opts)
	defer mgr.CloseAll()
	prof, err := codingProduct(codingOptions{dir: f.Dir, workspace: []string{f.Root}, stateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := web.NewHostServiceWithSessions(mgr, web.WithProduct(prof), server.WithPresets(sessionPresets()))

	for _, product := range []string{"", "coding"} {
		for preset, edits := range map[string]bool{"": true, "reviewer": false, "coding,reviewer,-tools": true} {
			req := &webv1.CreateSessionRequest{Product: product}
			if preset != "" {
				req.Preset = &webv1.Preset{Name: preset}
			}
			resp, err := svc.CreateSession(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			app, ok := mgr.Get(ctx, resp.Msg.GetSessionId())
			if !ok {
				t.Fatal("no session")
			}
			got := f.Probe(t, app)
			if slices.Contains(got.Tools, "edit_file") != edits || !slices.Contains(got.Tools, "read_file") || !slices.Contains(got.Tools, "load_skill") {
				t.Errorf("product %q, preset %q: tools %v, want edits %v", product, preset, got.Tools, edits)
			}
			// A reviewer reads diffs, though this profile has no git section.
			if preset == "reviewer" && !slices.Contains(got.Tools, "git_diff") {
				t.Errorf("product %q: the reviewer has no git_diff: %v", product, got.Tools)
			}
			// The config's instructions follow every preset's prompt.
			if !slices.Contains(got.Prompt, "config") {
				t.Errorf("product %q, preset %q lost the config's instructions", product, preset)
			}
		}
	}
	for _, bad := range []string{"codign", f.Dir, "./" + "reviewer"} {
		if _, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Preset: &webv1.Preset{Name: bad}})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("preset %q: %v, want InvalidArgument", bad, err)
		}
	}
}

// A session whose preset is gone says so after a restart. Without the preset it
// could open with tools that its preset had hidden.
func TestASessionWhosePresetIsGoneDoesNotOpen(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	own := filepath.Join(home, ".chakra", "presets", "mine")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "preset.json"), []byte(`{"tools": "read-only"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f := surfacestest.NewFixture(t)
	runs, state := store.NewInMemoryRunStore(), t.TempDir()
	start := func() (*web.SessionManager, *web.HostService) {
		mgr := newSessionManager(&appOptions{
			configPath: f.ConfigPath(), workspace: []string{f.Root}, workspaceConfig: f.WorkspacePath(),
			checkpointStore: t.TempDir(), store: runs,
		})
		prof, err := codingProduct(codingOptions{dir: f.Dir, workspace: []string{f.Root}, stateDir: state, store: runs})
		if err != nil {
			t.Fatal(err)
		}
		return mgr, web.NewHostServiceWithSessions(mgr, web.WithProduct(prof), server.WithPresets(sessionPresets()))
	}
	mgr, svc := start()
	var ids []string
	for _, product := range []string{"", "coding"} {
		resp, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Product: product, Preset: &webv1.Preset{Name: "mine"}}))
		if err != nil {
			t.Fatal(err)
		}
		app, _ := mgr.Get(ctx, resp.Msg.GetSessionId())
		f.Probe(t, app)
		ids = append(ids, resp.Msg.GetSessionId())
	}
	mgr.CloseAll()

	if err := os.Rename(own, own+"-old"); err != nil {
		t.Fatal(err)
	}
	mgr, svc = start()
	defer mgr.CloseAll()
	for _, id := range ids {
		_, err := svc.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: id}))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), `no preset "mine"`) {
			t.Errorf("session %s: %v, want FailedPrecondition that names the preset", id, err)
		}
	}
}
