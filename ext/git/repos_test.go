package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
)

// repoAt is repo in a directory called name, so a test can say what the repo
// is called.
func repoAt(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Rename(repo(t), dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func has(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func hasNot(t *testing.T, what, got string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(got, w) {
			t.Errorf("%s has %q:\n%s", what, w, got)
		}
	}
}

func TestReadsCoverEveryRepository(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	write(t, api, "a.txt", "one\nAPI\n")
	write(t, app, "a.txt", "one\nAPP\n")
	write(t, app, "new.txt", "n\n")
	s := source(t, Config{Roots: []string{api, app}})

	out, _ := call(t, s, "git_status", nil)
	has(t, "status", out, "=== api (", "=== app (", "?? new.txt")
	out, _ = call(t, s, "git_status", map[string]any{"repo": "api"})
	hasNot(t, "status of api", out, "===", "new.txt")

	out, _ = call(t, s, "git_diff", nil)
	has(t, "diff", out, "=== api (", "+API", "=== app (", "+APP", "  new.txt")
	out, _ = call(t, s, "git_diff", map[string]any{"repo": "app"})
	has(t, "diff of app", out, "+APP")
	hasNot(t, "diff of app", out, "+API", "===")
}

// A path picks its repository: a relative one starts at the first root, as it
// does for the file tools, or at the repo that is named.
func TestAPathPicksItsRepository(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	write(t, api, "a.txt", "one\nAPI\n")
	write(t, app, "a.txt", "one\nAPP\n")
	s := source(t, Config{Roots: []string{api, app}})
	real, err := filepath.EvalSymlinks(app)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args map[string]any
		want string // "" when it is refused
	}{
		{map[string]any{"path": "a.txt"}, "+API"},
		{map[string]any{"path": filepath.Join(app, "a.txt")}, "+APP"},
		{map[string]any{"path": filepath.Join(real, "a.txt")}, "+APP"},
		{map[string]any{"path": "a.txt", "repo": "app"}, "+APP"},
		{map[string]any{"path": filepath.Join(api, "a.txt"), "repo": "app"}, ""},
		{map[string]any{"path": "../../elsewhere"}, ""},
		{map[string]any{"repo": "nope"}, ""},
	} {
		out, isErr := call(t, s, "git_diff", c.args)
		if isErr != (c.want == "") {
			t.Errorf("%v: refused = %v\n%s", c.args, isErr, out)
		}
		has(t, "diff", out, c.want)
	}
}

// A commit is in one repository, so with several the call says which.
func TestOneRepositoryToolsNeedRepo(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	write(t, app, "a.txt", "APP\n")
	s := source(t, Config{Roots: []string{api, app}, Mutations: true})
	for tool, args := range map[string]map[string]any{
		"git_log":    {},
		"git_diff":   {"commit": "HEAD"},
		"git_commit": {"message": "m", "all": true},
		"git_branch": {"name": "b"},
	} {
		out, isErr := call(t, s, tool, args)
		if !isErr {
			t.Errorf("%s ran with no repo:\n%s", tool, out)
		}
		has(t, tool, out, "2 repositories", "api, app")
		args["repo"] = "app"
		if out, isErr := call(t, s, tool, args); isErr {
			t.Errorf("%s in app: %s", tool, out)
		}
	}
	if got := sh(t, api, "log", "--format=%s"); got != "initial\n" {
		t.Errorf("api's log = %q", got)
	}
	if got := strings.TrimSpace(sh(t, api, "branch", "--show-current")); got != "main" {
		t.Errorf("api is on %s", got)
	}
	if out, isErr := call(t, s, "git_log", map[string]any{"path": filepath.Join(app, "a.txt")}); isErr {
		t.Errorf("git_log of a path in app: %s", out)
	}
}

func TestDefinitionsNameTheRepositoriesOnlyWithSeveral(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	for _, c := range []struct {
		roots []string
		want  bool
	}{{[]string{api}, false}, {[]string{api, filepath.Join(api, "lib")}, false}, {[]string{api, app}, true}} {
		defs, _ := source(t, Config{Roots: c.roots, Mutations: true, Review: &ReviewConfig{}, WorktreeDir: t.TempDir()}).Tools(context.Background())
		for _, d := range defs {
			_, got := d.InputSchema.(map[string]any)["properties"].(map[string]any)["repo"]
			if got != c.want || strings.Contains(d.Description, "app at ") != c.want {
				t.Errorf("%v: %s takes repo = %v, want %v\n%s", c.roots, d.Name, got, c.want, d.Description)
			}
		}
	}
}

func TestAFolderOutsideGitIsLeftOut(t *testing.T) {
	plain, app := t.TempDir(), repoAt(t, "app")
	write(t, plain, "p.txt", "p\n")
	write(t, app, "a.txt", "APP\n")
	s := source(t, Config{Roots: []string{plain, app}})
	out, _ := call(t, s, "git_diff", nil)
	has(t, "diff", out, "+APP")
	hasNot(t, "diff", out, "===", "p.txt")
	out, isErr := call(t, s, "git_diff", map[string]any{"path": "p.txt"})
	if !isErr {
		t.Errorf("a path outside git was accepted:\n%s", out)
	}
	has(t, "refusal", out, "not in a git repository")
	if _, err := New(Config{Roots: []string{plain}}); !errors.Is(err, ErrNoRepository) {
		t.Errorf("err = %v, want ErrNoRepository", err)
	}
}

// A large diff in one repository leaves the other's whole.
func TestTheOutputCapIsShared(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	write(t, api, "a.txt", strings.Repeat("long line\n", 5000))
	write(t, app, "a.txt", "APP\n")
	out, _ := call(t, source(t, Config{Roots: []string{api, app}, MaxOutput: 2000}), "git_diff", nil)
	has(t, "diff", out, "+APP", "output truncated")
	if len(out) > 2500 {
		t.Errorf("%d bytes with a cap of 2000", len(out))
	}
}

// The turn's diff covers both repositories, and leaves out one it didn't
// change.
func TestATurnsDiffCoversEveryRepository(t *testing.T) {
	api, app, idle := repoAt(t, "api"), repoAt(t, "app"), repoAt(t, "idle")
	x, err := New(Config{Roots: []string{api, app, idle}})
	if err != nil {
		t.Fatal(err)
	}
	if got := x.diffText(""); got != "no turn has ended yet" {
		t.Errorf("/diff before a turn: %s", got)
	}
	turn := func(fn func()) {
		t.Helper()
		if err := x.TurnStart(context.Background()); err != nil {
			t.Fatal(err)
		}
		fn()
		x.TurnEnd(context.Background(), nil, nil)
	}
	turn(func() {
		write(t, api, "a.txt", "one\nAPI\n")
		write(t, app, "new.txt", "n\n")
	})
	d := x.LastTurn()
	if len(d.Repos) != 2 || d.Repos[0].Name != "api" || d.Repos[1].Name != "app" || d.Files != 2 || d.Added != 2 || d.Deleted != 1 {
		t.Errorf("turn = %+v", d)
	}
	has(t, "/diff", x.diffText(""), "2 files in 2 repositories (+2 -1)", "=== api (", "+API", "=== app (", "new.txt")
	hasNot(t, "/diff", x.diffText(""), "idle")

	turn(func() { write(t, app, "new.txt", "m\n") })
	has(t, "/diff", x.diffText(""), "changed 1 file (", "=== app (")

	turn(func() {})
	if got := x.diffText(""); got != "this turn changed no files" {
		t.Errorf("/diff after an idle turn: %s", got)
	}
}

// Two folders of one repository are one repo, so a change shows once, and a
// change elsewhere in the repository isn't the workspace's.
func TestTwoFoldersOfOneRepository(t *testing.T) {
	dir := repo(t)
	write(t, dir, "web/w.txt", "w\n")
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-qm", "web")
	x, err := New(Config{Roots: []string{filepath.Join(dir, "lib"), filepath.Join(dir, "web")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.TurnStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "lib/b.go", "package b\n")
	write(t, dir, "web/new.txt", "n\n")
	write(t, dir, "a.txt", "outside\n")
	x.TurnEnd(context.Background(), nil, nil)
	d := x.LastTurn()
	if len(d.Repos) != 1 || d.Files != 2 {
		t.Errorf("turn = %+v, want 2 files in one repo", d)
	}
	hasNot(t, "patch", d.Patch, "outside", "===")
	out, _ := call(t, x.Source(), "git_diff", nil)
	has(t, "diff", out, "+package b", "  web/new.txt")
}

func TestReviewCoversEveryRepository(t *testing.T) {
	api, app := repoAt(t, "api"), repoAt(t, "app")
	write(t, api, "a.txt", "one\nAPI\n")
	s := source(t, Config{Roots: []string{api, app}, Review: &ReviewConfig{}})
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "x"}, chakratest.StubTurn{Text: findingsJSON},
		chakratest.StubTurn{Text: "x"}, chakratest.StubTurn{Text: findingsJSON})
	s.rev.host = host.SubAgentHost{Provider: stub, OnEvent: func(agent.SubAgentEvent) {}}
	review := func(line string) string {
		t.Helper()
		target, instr, err := parseReviewArgs(line)
		if err != nil {
			t.Fatal(err)
		}
		n := len(stub.Requests())
		if _, _, err := s.rev.review(context.Background(), target, instr); err != nil {
			t.Fatal(err)
		}
		return stub.Requests()[n].Messages[0].Text
	}
	task := review("")
	has(t, "task", task, "+API", "=== api (", "several repositories")
	hasNot(t, "task", task, "=== app (")

	write(t, app, "a.txt", "one\nAPP\n")
	has(t, "task", review(""), "+API", "+APP", "=== app (", "several repositories")

	if _, _, err := s.rev.review(context.Background(), DiffTarget{Base: "nope"}, ""); err == nil || errors.Is(err, ErrNothingToReview) {
		t.Errorf("a base neither has: err = %v", err)
	}
	if target, _, err := parseReviewArgs("commit HEAD in app -- look"); err != nil || target != (DiffTarget{Commit: "HEAD", Repo: "app"}) {
		t.Errorf("parsed %+v, %v", target, err)
	}
}

// git compares a file's size and time with its index, and reads the file only
// when the index is no newer than that time. A turn can edit a file in the
// second it was committed and keep its size. The snapshot works on a copy of
// the index, so the copy needs the index's own time for git to look.
func TestASnapshotSeesASameSizeEditInTheSecondOfTheCommit(t *testing.T) {
	dir := repo(t)
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	touch := func(rel string) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(dir, rel), at, at); err != nil {
			t.Fatal(err)
		}
	}
	// A test can't set a file's change time, so git leaves it out here.
	sh(t, dir, "config", "core.trustctime", "false")
	touch("a.txt")
	sh(t, dir, "add", "-A")
	touch(".git/index")
	x, err := New(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.TurnStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "one\nTWO\n")
	touch("a.txt")
	x.TurnEnd(context.Background(), nil, nil)
	if d := x.LastTurn(); d.Files != 1 || !strings.Contains(d.Patch, "+TWO") {
		t.Errorf("turn = %+v, want a.txt's edit", d)
	}
}
