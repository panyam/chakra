package main

import (
	"testing"

	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func TestBuildAppMakesTheSharedApp(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := buildApp(appOptions{
		configPath:      f.ConfigPath(),
		workspace:       []string{f.Root},
		workspaceConfig: f.WorkspacePath(),
		checkpointStore: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	surfacestest.Check(t, f.Probe(t, app), surfacestest.Want())
}

func TestPresetFlagKeepsOneStuckDetector(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := buildApp(appOptions{
		configPath:      f.ConfigPath(),
		workspace:       []string{f.Root},
		workspaceConfig: f.WorkspacePath(),
		checkpointStore: t.TempDir(),
		preset:          "coding",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	surfacestest.Check(t, f.Probe(t, app), surfacestest.Want())
}
