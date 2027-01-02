package coding

import (
	"context"
	"testing"

	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func TestBuildMakesTheSharedApp(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := Spec{Dir: f.Dir, Root: f.Root, CheckpointStore: t.TempDir()}.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	surfacestest.Check(t, f.Probe(t, app), surfacestest.Want())
}

func TestInstructionsOffLoadsNone(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := Spec{Dir: f.Dir, Root: f.Root, CheckpointStore: t.TempDir(), Instructions: "off"}.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	want := surfacestest.Want()
	want.Prompt = []string{"config", "skills"}
	surfacestest.Check(t, f.Probe(t, app), want)
}
