package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panyam/chakra/host"
)

var _ host.RootAdder = (*Extension)(nil)

// eventually polls until ok, since the stub handles a notification after the
// call that sent it has returned.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func folderChanges(root string) string {
	b, _ := os.ReadFile(filepath.Join(root, stubFolderChangesFile))
	return string(b)
}

func TestAnAddedRootGetsDiagnosticsUntilItIsRemoved(t *testing.T) {
	a := workspace(t, map[string]string{"a.go": "package a\n"})
	b := workspace(t, map[string]string{"b.go": "package b\n"})
	e := newStubExtension(t, a, stubScript{Diagnostics: map[string][]diagnostic{"*": {{Message: "broken", Severity: severityError}}}},
		WriteSpec{Tool: "edit_file", Paths: pathArg})
	file := filepath.Join(b, "b.go")
	edit := func() string {
		t.Helper()
		res, err := e.Middleware()[0](context.Background(), callInfo("edit_file", file), okResult("wrote it"))
		if err != nil {
			t.Fatal(err)
		}
		return resultText(res)
	}
	if got := edit(); strings.Contains(got, "broken") {
		t.Fatalf("a file outside the roots was checked: %s", got)
	}

	for range 2 { // the second call is a no-op
		if err := e.AddRoot(b); err != nil {
			t.Fatal(err)
		}
	}
	if got := edit(); !strings.Contains(got, "broken") {
		t.Fatalf("no diagnostics for the added root: %s", got)
	}
	if len(e.trackedFiles()) != 1 {
		t.Fatalf("tracked %v, want the edited file", e.trackedFiles())
	}
	if got := folderChanges(a); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"added":[{"name":"`+filepath.Base(b)+`","uri":"`+pathToURI(b)+`"}]`) {
		t.Fatalf("the server got %q, want one added folder", got)
	}

	if err := e.RemoveRoot(b); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the removal", func() bool {
		return strings.Contains(folderChanges(a), `"removed":[{"name":"`+filepath.Base(b)+`"`)
	})
	if got := e.trackedFiles(); len(got) != 0 {
		t.Errorf("still tracking %v", got)
	}
	if got := edit(); strings.Contains(got, "broken") {
		t.Errorf("a removed root is still checked: %s", got)
	}
	if err := e.RemoveRoot(a); err == nil {
		t.Error("a configured root was removed")
	}
	if err := e.RemoveRoot(t.TempDir()); err != nil {
		t.Errorf("a directory that isn't a root: %v", err)
	}
}

// An open file in a root that overlaps the removed one stays open.
func TestRemovingANestedRootKeepsTheOuterOnesFiles(t *testing.T) {
	a := workspace(t, map[string]string{"sub/a.go": "package a\n"})
	e := newStubExtension(t, a, stubScript{})
	sub := filepath.Join(a, "sub")
	if err := e.AddRoot(sub); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.clients[0].sync(filepath.Join(sub, "a.go")); err != nil {
		t.Fatal(err)
	}
	if err := e.RemoveRoot(sub); err != nil {
		t.Fatal(err)
	}
	if got := e.trackedFiles(); len(got) != 1 {
		t.Errorf("tracked %v, want the file under the outer root", got)
	}
}

func TestTheMapCoversAnAddedRoot(t *testing.T) {
	big := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		big[n+".go"] = "package big\n"
	}
	a, b := workspace(t, big), workspace(t, map[string]string{"sibling.go": "package b\n"})
	spec := stubSpec(t, stubScript{Symbols: map[string][]documentSymbol{"*": {sym("Thing", 0, 0)}}})
	e, err := New(Config{Roots: []string{a}, Servers: []ServerSpec{spec}, RepoMap: &RepoMapConfig{MaxFiles: 3}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	eventually(t, "the first map", func() bool { return e.repoMap.get() != "" })

	if err := e.AddRoot(b); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the sibling in the map", func() bool { return strings.Contains(e.repoMap.get(), "sibling.go") })
	if got := e.repoMap.get(); !strings.Contains(got, "3 file(s) were never indexed") {
		t.Errorf("the map doesn't say what the cap left out:\n%s", got)
	}
}

func TestAMapPassThatWasReplacedDoesNotPublish(t *testing.T) {
	m := &repoMap{builds: 2}
	m.set(1, "old")
	if got := m.get(); got != "" {
		t.Errorf("published %q", got)
	}
	m.set(2, "new")
	if got := m.get(); got != "new" {
		t.Errorf("got %q", got)
	}
}
