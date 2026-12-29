package coding

import (
	"context"
	"testing"

	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func TestBuildMakesTheSharedApp(t *testing.T) {
	f := surfacestest.NewFixture(t)
	app, err := Profile{Dir: f.Dir, Root: f.Root, CheckpointStore: t.TempDir()}.Build(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	want := surfacestest.Want()
	want.StuckNotes = 2 // the config's detector, and the coding agent's own
	surfacestest.Check(t, f.Probe(t, app), want)
}
