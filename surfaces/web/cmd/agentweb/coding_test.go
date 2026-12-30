package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	web "github.com/panyam/chakra/surfaces/web"
)

func codingDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := `{"approval": {"mode": "ask"}, "connections": {"active": "local", "connections": {"local": {"type": "lmstudio", "model": "qwen"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCodingFlagsAreChecked(t *testing.T) {
	dir := codingDir(t)
	for _, c := range []struct {
		o    codingOptions
		want string
	}{
		{codingOptions{dir: dir}, "needs --coding-workspace"},
		{codingOptions{dir: dir, workspace: []string{"a"}, fixture: "b"}, "can't both be set"},
		{codingOptions{dir: t.TempDir(), workspace: []string{"a"}}, "config.json"},
		{codingOptions{dir: dir, workspace: []string{"a"}, instructions: "no-such-agent"}, "no preset"},
		{codingOptions{dir: dir, workspace: []string{dir, filepath.Join(dir, "missing")}}, "missing"},
		{codingOptions{dir: dir, workspace: []string{filepath.Join(dir, "config.json")}}, "not a directory"},
	} {
		if _, err := codingProfile(c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want %q", c.o, err, c.want)
		}
	}
}

// Each coding session on a fixture gets its own fresh copy, so two browser
// tabs don't edit the same files.
func TestEachCodingSessionGetsItsOwnFixtureCopy(t *testing.T) {
	fixture := t.TempDir()
	if err := os.WriteFile(filepath.Join(fixture, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prof, err := codingProfile(codingOptions{dir: codingDir(t), fixture: fixture, stateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if prof.Name != "coding" || prof.Path != "/code/" {
		t.Errorf("profile = %q at %q", prof.Name, prof.Path)
	}
	var roots []string
	for _, id := range []string{"coding-a", "coding-b"} {
		app, err := prof.Build(context.Background(), web.SessionSpec{ID: id})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		rs := app.Roots()
		if len(rs) != 1 {
			t.Fatalf("roots = %v", rs)
		}
		root := strings.TrimPrefix(rs[0].URI, "file://")
		if _, err := os.Stat(filepath.Join(root, "main.go")); err != nil {
			t.Errorf("session root %s lacks the fixture: %v", root, err)
		}
		if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
			t.Errorf("session root %s isn't a git repository", root)
		}
		roots = append(roots, root)
	}
	if roots[0] == roots[1] {
		t.Errorf("both sessions work in %s", roots[0])
	}
}

// A coding session's folder is named by its id, so a session the store
// resumes after a restart works on the same files, and closing it removes
// them (#244).
func TestCodingSessionResumesOnItsOwnFolder(t *testing.T) {
	fixture := t.TempDir()
	if err := os.WriteFile(filepath.Join(fixture, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	prof, err := codingProfile(codingOptions{dir: codingDir(t), fixture: fixture, stateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	rootOf := func(id string) string {
		t.Helper()
		app, err := prof.Build(context.Background(), web.SessionSpec{ID: id})
		if err != nil {
			t.Fatal(err)
		}
		defer app.Close()
		return strings.TrimPrefix(app.Roots()[0].URI, "file://")
	}
	root := rootOf("coding-x")
	if err := os.WriteFile(filepath.Join(root, "edit.txt"), []byte("the agent's work"), 0o644); err != nil {
		t.Fatal(err)
	}
	if again := rootOf("coding-x"); again != root {
		t.Fatalf("resumed on %s, want %s", again, root)
	}
	if _, err := os.Stat(filepath.Join(root, "edit.txt")); err != nil {
		t.Errorf("resuming recopied the fixture over the session's edits: %v", err)
	}
	prof.Close("coding-x")
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("Close left %s behind: %v", root, err)
	}
	if err := os.MkdirAll(filepath.Join(state, "coding-y"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := prof.Build(context.Background(), web.SessionSpec{ID: "coding-y"}); err == nil || !strings.Contains(err.Error(), "fixture is gone") {
		t.Errorf("resuming with no fixture copy: err = %v, want a refusal", err)
	}
}

func gitRepo(t *testing.T, dir, branch string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", branch).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func TestCodingSourcesDescribeTheFolders(t *testing.T) {
	base := t.TempDir()
	api, app, notes := gitRepo(t, filepath.Join(base, "api", "main"), "main"), gitRepo(t, filepath.Join(base, "app", "main"), "fix"), filepath.Join(base, "notes")
	if err := os.Mkdir(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	prof, err := codingProfile(codingOptions{dir: codingDir(t), workspace: []string{api, app, notes, api + "/"}, stateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	want := []web.Source{
		{ID: api, Name: "api/main", Detail: api, Branch: "main"},
		{ID: app, Name: "app/main", Detail: app, Branch: "fix"},
		{ID: notes, Name: "notes", Detail: notes},
	}
	if got := prof.Sources(context.Background()); !slices.Equal(got, want) {
		t.Errorf("sources = %+v\nwant %+v", got, want)
	}
	fixture, err := codingProfile(codingOptions{dir: codingDir(t), fixture: api, stateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if fixture.Sources != nil {
		t.Error("a fixture server offers sources")
	}
}

// A session works in the folders it picked, in that order, and in no other
// one. A folder outside git is fine, with the config's git turned on.
func TestACodingSessionWorksInItsSources(t *testing.T) {
	base := t.TempDir()
	api, app, notes := gitRepo(t, filepath.Join(base, "api"), "main"), gitRepo(t, filepath.Join(base, "app"), "main"), filepath.Join(base, "notes")
	if err := os.Mkdir(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := codingDir(t)
	if err := os.WriteFile(filepath.Join(dir, "workspace.json"), []byte(`{"git": {"review": true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	prof, err := codingProfile(codingOptions{dir: dir, workspace: []string{api, app, notes}, stateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, pick := range [][]string{{app, api}, {notes}, {notes, api}} {
		s, err := prof.Build(context.Background(), web.SessionSpec{ID: "coding-" + strconv.Itoa(len(pick)) + filepath.Base(pick[0]), Sources: pick})
		if err != nil {
			t.Fatalf("%v: %v", pick, err)
		}
		var got []string
		for _, r := range s.Roots() {
			got = append(got, strings.TrimPrefix(r.URI, "file://"))
		}
		s.Close()
		if !slices.Equal(got, pick) {
			t.Errorf("roots = %v, want %v", got, pick)
		}
	}
}
