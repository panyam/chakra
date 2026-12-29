package coding

import (
	"context"
	"testing"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func TestBuildMakesTheSharedApp(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := Profile{Dir: f.Dir, Root: f.Root, CheckpointStore: t.TempDir()}.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	surfacestest.Check(t, f.Probe(t, app), surfacestest.Want())
}

// The harness's config has no stuck block, and the coding agent still gets
// the detector (#285).
func TestPresetAddsTheStuckDetector(t *testing.T) {
	cfg := &host.Config{}
	if err := ApplyPreset("coding", cfg); err != nil || cfg.Stuck == nil || !cfg.Stuck.IgnoreTimings {
		t.Errorf("stuck = %+v, err %v", cfg.Stuck, err)
	}
	cfg = &host.Config{Stuck: &host.StuckDetectorConfig{Repeats: 5, Policy: "stop"}}
	Preset(cfg)
	if *cfg.Stuck != (host.StuckDetectorConfig{Repeats: 5, Policy: "stop", IgnoreTimings: true}) {
		t.Errorf("the config's own settings changed: %+v", *cfg.Stuck)
	}
	if err := ApplyPreset("codign", &host.Config{}); err == nil {
		t.Error("an unknown preset was accepted")
	}
}

func TestInstructionsOffLoadsNone(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := Profile{Dir: f.Dir, Root: f.Root, CheckpointStore: t.TempDir(), Instructions: "off"}.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	want := surfacestest.Want()
	want.Prompt = []string{"config", "skills"}
	surfacestest.Check(t, f.Probe(t, app), want)
}
