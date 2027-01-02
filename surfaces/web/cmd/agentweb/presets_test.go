package main

import (
	"bytes"
	"context"
	"os"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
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
			resp, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Product: product, Preset: preset}))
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
			// The config's instructions follow every preset's prompt.
			if !slices.Contains(got.Prompt, "config") {
				t.Errorf("product %q, preset %q lost the config's instructions", product, preset)
			}
		}
	}
	for _, bad := range []string{"codign", f.Dir, "./" + "reviewer"} {
		if _, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Preset: bad})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("preset %q: %v, want InvalidArgument", bad, err)
		}
	}
}
