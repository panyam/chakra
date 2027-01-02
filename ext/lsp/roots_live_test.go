//go:build lsp_live

package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveAnAddedRootIsTypeChecked adds a second module to a running server.
// A stub can't show that the server loads the folder: a file outside every
// folder gets a warning and no type errors.
func TestLiveAnAddedRootIsTypeChecked(t *testing.T) {
	root, spec := liveWorkspace(t)
	other, _ := liveWorkspace(t)
	e, err := New(Config{
		Roots: []string{root}, Servers: []ServerSpec{spec},
		Writes:             []WriteSpec{{Tool: "edit_file", Paths: pathArg}},
		DiagnosticsTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.AddRoot(other); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(other, "broken.go")
	if err := os.WriteFile(file, []byte("package livetest\n\nfunc Three() string { return Get() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := e.Middleware()[0](context.Background(), callInfo("edit_file", file), okResult("wrote it"))
	if err != nil {
		t.Fatal(err)
	}
	// Get is in lib.go, so the error needs the whole package loaded.
	if got := resultText(res); !strings.Contains(got, "cannot use Get()") {
		t.Fatalf("no type error from the added module:\n%s", got)
	}
}
