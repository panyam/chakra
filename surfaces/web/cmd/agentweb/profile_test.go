package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/panyam/chakra/surfaces/profiles"
)

func TestProfileFillsTheFlagsNobodyPassed(t *testing.T) {
	state := t.TempDir()
	t.Setenv(profiles.FolderEnv, state)
	dir := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.json", "workspace.json"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ = filepath.EvalSymlinks(dir)
	state, _ = filepath.EvalSymlinks(state)
	for _, tt := range []struct {
		about                    string
		args                     []string
		demo                     bool
		config, workspace, store string
	}{
		{"no flags", nil, false, filepath.Join(dir, "config.json"), filepath.Join(dir, "workspace.json"), "sqlite://" + filepath.Join(state, "sessions.db")},
		{"two flags", []string{"-config", "mine.json", "-session-store", ""}, false, "mine.json", filepath.Join(dir, "workspace.json"), ""},
		{"the demo model", nil, true, "", "", "sqlite://" + filepath.Join(state, "sessions.db")},
	} {
		t.Run(tt.about, func(t *testing.T) {
			fl := flag.NewFlagSet("agentweb", flag.ContinueOnError)
			config, workspace := fl.String("config", "", ""), fl.String("workspace-config", "", "")
			store, checkpoints := fl.String("session-store", "", ""), fl.String("checkpoint-store", "", "")
			if err := fl.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			claim, err := useProfile(fl, dir, tt.demo, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer claim.Close()
			if *config != tt.config || *workspace != tt.workspace || *store != tt.store || *checkpoints != filepath.Join(state, "checkpoints") {
				t.Errorf("config %q, workspace %q, store %q, checkpoints %q", *config, *workspace, *store, *checkpoints)
			}
		})
	}
}
