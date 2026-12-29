package main

import (
	"context"
	"testing"

	"github.com/panyam/chakra/surfaces/internal/surfacestest"
)

func TestBuildAppMakesTheSharedApp(t *testing.T) {
	for _, preset := range []string{"", "coding"} {
		f := surfacestest.NewFixture(t)
		root, v := newRoot()
		if err := root.ParseFlags([]string{
			"--config", f.ConfigPath(),
			"--workspace", f.Root,
			"--workspace-config", f.WorkspacePath(),
			"--checkpoint-store", t.TempDir(),
			"--preset", preset,
		}); err != nil {
			t.Fatal(err)
		}
		setup, err := buildApp(context.Background(), v, nil, nil, &discard{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		surfacestest.Check(t, f.Probe(t, setup.app), surfacestest.Want())
		setup.close()
	}
}
