package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	web "github.com/panyam/chakra/surfaces/web"
)

// Anyone who can reach agentweb can send a slash command, so no kind of
// session may add a directory the server wasn't started with.
func TestAddDirCantLeaveTheServersDirectories(t *testing.T) {
	served, other, outside, cfgRoot := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"model": {"baseUrl": "http://x", "model": "m"}, "roots": ["`+cfgRoot+`"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(served, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	coding := func(o codingOptions, pick ...string) func() (*host.App, error) {
		o.dir, o.stateDir = codingDir(t), t.TempDir()
		return func() (*host.App, error) {
			prof, err := codingProfile(o)
			if err != nil {
				return nil, err
			}
			return prof.Build(context.Background(), web.SessionSpec{ID: "coding-a", Sources: pick})
		}
	}
	for _, c := range []struct {
		name  string
		build func() (*host.App, error)
		add   map[string]bool // directory to whether it is accepted
	}{
		{"chat", func() (*host.App, error) {
			return buildApp(appOptions{demo: true, workspace: []string{served}, checkpointStore: t.TempDir()})
		}, map[string]bool{served: true, outside: false}},
		{"byok", func() (*host.App, error) {
			return buildSessionApp(appOptions{configPath: cfg, workspace: []string{served}},
				&webv1.ProviderSpec{Type: "lmstudio", Model: "m"})
		}, map[string]bool{cfgRoot: true, served: false, outside: false}},
		{"coding on a workspace", coding(codingOptions{workspace: []string{served, other}}, served), map[string]bool{served: true, other: true, outside: false}},
		{"coding on a fixture", coding(codingOptions{fixture: served}), map[string]bool{served: false, outside: false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, err := c.build()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			for dir, ok := range c.add {
				if _, err := app.Dispatch(context.Background(), "/add-dir "+dir); (err == nil) != ok {
					t.Errorf("/add-dir %s: err = %v, want accepted = %v", dir, err, ok)
				}
			}
		})
	}
}
