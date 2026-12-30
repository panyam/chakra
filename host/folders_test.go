package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// folderTurn runs one turn in which the model asks for path. It returns what
// the user was asked and what the model was told.
func folderTurn(t *testing.T, root, path string, yes bool, opts ...AppOption) (app *App, asked []string, told string) {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"path": path})
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: AddFolderTool, Args: core.NewRawJSON(args)}}},
		chakratest.StubTurn{Text: "done"},
	)
	ui := func(_ context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
		asked = append(asked, req.Message)
		if yes {
			return core.ElicitationResult{Action: "accept", Content: map[string]any{"approve": true, "confirm": true}}, nil
		}
		return core.ElicitationResult{Action: "decline"}, nil
	}
	cfg := testConfig(newRootsServer(t).url)
	cfg.Roots = []string{root}
	cfg.Approval = &ApprovalConfig{Mode: "read-only-auto"}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""),
		append([]AppOption{WithProvider(stub), WithElicitationUI(ui)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	for _, m := range app.history {
		if m.Role == agent.RoleTool {
			told += m.Text
		}
	}
	return app, asked, told
}

func realDir(t *testing.T, parts ...string) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d = filepath.Join(append([]string{d}, parts...)...)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheModelAsksForAFolder(t *testing.T) {
	for _, c := range []struct {
		name, path string
		yes        bool
		asks       string // what the question contains, "" when nobody is asked
		added      bool
		told       string
	}{
		{"a new one beside", "../fix", true, "Create the folder", true, "was created"},
		{"a new one inside", "sub", true, "Create the folder", true, "was created"},
		{"one inside that exists", "have", true, "Let this session", true, "is now one of"},
		{"declined", "../fix", false, "Create the folder", false, ""},
		{"one beside that exists", "../personal", true, "", false, "already exists and is outside"},
		{"a new one elsewhere", "../personal/new", true, "", false, "is neither"},
		{"a file", "f.txt", true, "", false, "is a file"},
		{"the parent", "..", true, "", false, "already exists and is outside"},
		{"no parent folder", "../a/b", true, "", false, "neither does the folder it would be in"},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := realDir(t)
			root := filepath.Join(base, "main")
			for _, d := range []string{"main/have", "personal"} {
				if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "f.txt"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(root, c.path)
			_, statErr := os.Stat(want)
			log, exts := rootExts(nil)
			app, asked, told := folderTurn(t, root, c.path, c.yes, WithExtension(append(exts, NewFoldersExtension())...), WithAllowedRoots(root))

			if c.asks == "" && len(asked) > 0 {
				t.Errorf("asked %q, want no question", asked)
			}
			if c.asks != "" && (len(asked) != 1 || !strings.Contains(asked[0], c.asks) || !strings.Contains(asked[0], want)) {
				t.Errorf("asked %q, want %q with %s", asked, c.asks, want)
			}
			if !strings.Contains(told, c.told) {
				t.Errorf("the model was told %q, want %q", told, c.told)
			}
			if got := slices.Contains(app.roots.dirs(), want); got != c.added {
				t.Errorf("folders = %q, added = %v, want %v", app.roots.dirs(), got, c.added)
			}
			if c.added != slices.Contains(*log, "first add "+want) {
				t.Errorf("extension calls = %q", *log)
			}
			if _, err := os.Stat(want); !c.added && (err == nil) != (statErr == nil) {
				t.Errorf("%s: exists = %v, was %v", want, err == nil, statErr == nil)
			}
		})
	}
}

func TestAFolderThatAnExtensionRefusesIsNotLeftBehind(t *testing.T) {
	root := realDir(t, "main")
	_, exts := rootExts(errors.New("no handle"))
	app, _, told := folderTurn(t, root, "../fix", true, WithExtension(append(exts, NewFoldersExtension())...), WithAllowedRoots(root))
	if !strings.Contains(told, "no handle") {
		t.Errorf("the model was told %q", told)
	}
	fix := filepath.Join(filepath.Dir(root), "fix")
	if _, err := os.Stat(fix); err == nil {
		t.Errorf("%s was left behind", fix)
	}
	if insideAny(app.roots.allowedDirs(), fix) {
		t.Error("the refused folder is still allowed")
	}
}

// A terminal's own user can name any folder.
func TestWithoutALimitAnyFolderCanBeAsked(t *testing.T) {
	root, other := realDir(t, "main"), realDir(t, "other")
	app, asked, _ := folderTurn(t, root, other, true, WithExtension(NewFoldersExtension()))
	if len(asked) != 1 || !slices.Contains(app.roots.dirs(), other) {
		t.Errorf("asked %q, folders %q", asked, app.roots.dirs())
	}
}

func TestAddedFoldersComeBackWithTheirRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	root := realDir(t, "main")
	fix, gone := filepath.Join(filepath.Dir(root), "fix"), filepath.Join(filepath.Dir(root), "gone")

	// Added before the session has a run, which the first turn creates.
	app, _, _ := folderTurn(t, root, "../fix", true, WithExtension(NewFoldersExtension()), WithAllowedRoots(root), WithRunStore(st))
	if _, _, err := app.addFolder(ctx, "../gone"); err != nil {
		t.Fatal(err)
	}
	runID := app.RunID()
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fix, "a.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	log, exts := rootExts(nil)
	again := rootsApp(t, newRootsServer(t), []string{root}, WithExtension(append(exts, NewFoldersExtension())...), WithAllowedRoots(root), WithRunStore(st))
	if err := again.Resume(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if got, want := again.roots.dirs(), []string{root, fix}; !slices.Equal(got, want) {
		t.Errorf("folders after a restart = %q, want %q", got, want)
	}
	if want := []string{"first add " + fix, "second add " + fix}; !slices.Equal(*log, want) {
		t.Errorf("extension calls = %q, want %q", *log, want)
	}

	// Another session doesn't get them.
	if err := again.AttachRun(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if got, want := again.roots.dirs(), []string{root}; !slices.Equal(got, want) {
		t.Errorf("another session's folders = %q, want %q", got, want)
	}
}

// Somebody can replace a folder with a link while the server is down.
func TestARestoredFolderThatBecameALinkIsLeftOut(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	root, secret := realDir(t, "main"), realDir(t, "secret")
	fix := filepath.Join(filepath.Dir(root), "fix")
	app, _, _ := folderTurn(t, root, "../fix", true, WithExtension(NewFoldersExtension()), WithAllowedRoots(root), WithRunStore(st))
	if err := os.Remove(fix); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, fix); err != nil {
		t.Fatal(err)
	}
	again := rootsApp(t, newRootsServer(t), []string{root}, WithExtension(NewFoldersExtension()), WithAllowedRoots(root), WithRunStore(st))
	if err := again.Resume(ctx, app.RunID()); err != nil {
		t.Fatal(err)
	}
	if got := again.roots.dirs(); len(got) != 1 {
		t.Errorf("folders = %q, want only %s", got, root)
	}
}
