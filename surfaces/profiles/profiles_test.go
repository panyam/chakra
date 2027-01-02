package profiles

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// folder makes a profile folder called name with a config.json.
func folder(t *testing.T, name string) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// home gives the test a home folder of its own, and no FolderEnv.
func home(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv(FolderEnv, "")
	return dir
}

func open(t *testing.T, spec string) *Profile {
	t.Helper()
	p, err := Open(spec)
	if err != nil || p == nil {
		t.Fatalf("Open(%q) = %v, %v", spec, p, err)
	}
	return p
}

func TestOpen(t *testing.T) {
	h := home(t)
	work := filepath.Join(h, ".chakra", "profiles", "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	dog := folder(t, "dogfood")
	elsewhere := filepath.Join(h, "elsewhere")
	t.Chdir(filepath.Dir(dog))
	for _, tt := range []struct {
		about, spec, env string
		name, dir, state string
	}{
		{"a name", "work", "", "work", work, work},
		{"a path", dog, "", "dogfood", dog, filepath.Join(h, ".chakra", "profiles", "dogfood")},
		{"a relative path", "./dogfood/", "", "dogfood", dog, filepath.Join(h, ".chakra", "profiles", "dogfood")},
		{"a path and the variable", dog, elsewhere, "dogfood", dog, elsewhere},
		{"a name and the variable", "x", work, "x", work, work},
		{"only the variable, on a new folder", "", elsewhere, "elsewhere", elsewhere, elsewhere},
	} {
		t.Run(tt.about, func(t *testing.T) {
			t.Setenv(FolderEnv, tt.env)
			p := open(t, tt.spec)
			if p.Name != tt.name || p.Dir != tt.dir || p.State != tt.state {
				t.Errorf("got %+v, want name %s, dir %s, state %s", p, tt.name, tt.dir, tt.state)
			}
		})
	}
	if p, err := Open(""); p != nil || err != nil {
		t.Errorf("no profile = %v, %v", p, err)
	}
	for _, spec := range []string{"wrok", h, "/"} {
		if p, err := Open(spec); err == nil {
			t.Errorf("Open(%q) = %+v, want an error", spec, p)
		}
	}
	if _, err := os.Stat(filepath.Join(h, ".chakra", "profiles", "wrok")); err == nil {
		t.Error("a mistyped name made a folder")
	}
}

func TestFlagsNameOnlyFilesThatExist(t *testing.T) {
	h := home(t)
	dir := folder(t, "dogfood")
	got, err := open(t, dir).Flags()
	if err != nil {
		t.Fatal(err)
	}
	if got["config"] != filepath.Join(dir, "config.json") ||
		got["session-store"] != "sqlite://"+filepath.Join(h, ".chakra", "profiles", "dogfood", "sessions.db") {
		t.Errorf("flags = %v", got)
	}
	if _, ok := got["workspace-config"]; ok {
		t.Errorf("no workspace.json, and flags = %v", got)
	}
}

func needsLocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("profiles take no locks on Windows")
	}
}

func TestOneServerPerProfile(t *testing.T) {
	needsLocks(t)
	home(t)
	p := open(t, folder(t, "dogfood"))
	if s, err := p.Running(); s != nil || err != nil {
		t.Fatalf("before any server: %v, %v", s, err)
	}
	ws := t.TempDir()
	c, err := p.Serve([]string{ws})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := p.Running(); err != nil || s == nil || s.URL != "" || s.PID != os.Getpid() {
		t.Fatalf("a starting server = %+v, %v", s, err)
	}
	if err := c.Listening("http://localhost:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Serve(nil); err == nil || !strings.Contains(err.Error(), "already running at http://localhost:1") {
		t.Errorf("a second server: %v", err)
	}
	if note, err := p.Use(); note != "" || err != nil {
		t.Errorf("the same folder beside its server: %q, %v", note, err)
	}
	want, _ := Folders([]string{ws})
	if s, _ := p.Running(); s == nil || s.URL != "http://localhost:1" || len(s.Workspace) != 1 || s.Workspace[0] != want[0] {
		t.Errorf("running = %+v", s)
	}
	// The record stays behind, as after a kill, and no longer counts.
	c.Close()
	if s, err := p.Running(); s != nil || err != nil {
		t.Errorf("after the server ended: %+v, %v", s, err)
	}
	if c, err = p.Serve(nil); err != nil {
		t.Fatalf("a server after the first ended: %v", err)
	}
	c.Close()
}

func TestTwoFoldersWithOneName(t *testing.T) {
	needsLocks(t)
	home(t)
	one, two := open(t, folder(t, "dogfood")), open(t, folder(t, "dogfood"))
	if one.State != two.State {
		t.Fatalf("states %s and %s, want one", one.State, two.State)
	}
	c, err := one.Serve(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := two.Use(); err == nil || !strings.Contains(err.Error(), one.Dir) {
		t.Errorf("beside the other folder's server: %v", err)
	}
	if _, err := two.Serve(nil); err == nil || !strings.Contains(err.Error(), one.Dir) {
		t.Errorf("a server beside the other folder's: %v", err)
	}
	c.Close()
	if note, err := two.Use(); err != nil || !strings.Contains(note, one.Dir) {
		t.Errorf("after the other folder: %q, %v", note, err)
	}
	if note, err := two.Use(); err != nil || note != "" {
		t.Errorf("the second time: %q, %v", note, err)
	}
}

// agentweb forgets its claim once it listens, and the lock has to hold until
// the process ends.
func TestAClaimOutlivesItsLastUse(t *testing.T) {
	needsLocks(t)
	home(t)
	p := open(t, folder(t, "dogfood"))
	if _, err := p.Serve(nil); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond) // finalizers run on a goroutine
	}
	if s, err := p.Running(); s == nil || err != nil {
		t.Errorf("after a garbage collection: %v, %v", s, err)
	}
}

// A profile from before #811 is in ~/.agentchat. It works from there, and the
// note says how to move it. Once it is in ~/.chakra, that one wins.
func TestAProfileInTheOldFolderStillOpens(t *testing.T) {
	h := home(t)
	dog := folder(t, "dogfood")
	old, moved := filepath.Join(h, ".agentchat", "dogfood"), filepath.Join(h, ".chakra", "profiles", "dogfood")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	p := open(t, dog)
	if p.State != old {
		t.Fatalf("state = %s, want %s", p.State, old)
	}
	if _, err := os.Stat(filepath.Join(h, ".chakra")); err == nil {
		t.Error("opening the old folder made the new one")
	}
	for range 2 {
		if note, err := p.Use(); err != nil || !strings.Contains(note, "mv \""+old+"\" \""+moved+"\"") {
			t.Errorf("note = %q, %v", note, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	p = open(t, dog)
	if note, err := p.Use(); p.State != moved || note != "" || err != nil {
		t.Errorf("after the move: %s, %q, %v", p.State, note, err)
	}
}

func TestAMovedProfileIsNotAnotherFolder(t *testing.T) {
	h := home(t)
	old, moved := filepath.Join(h, ".agentchat", "work"), filepath.Join(h, ".chakra", "profiles", "work")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, "work").Use(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	if note, err := open(t, "work").Use(); note != "" || err != nil {
		t.Errorf("note = %q, %v", note, err)
	}
}

func TestFileFallsBackToTheOldFolder(t *testing.T) {
	h := home(t)
	path, old := filepath.Join(h, ".chakra", "x.json"), filepath.Join(h, ".agentchat", "x.json")
	if got := File("x.json"); got != path {
		t.Errorf("neither exists: %s", got)
	}
	for _, f := range []string{old, path} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := File("x.json"); got != f {
			t.Errorf("got %s, want %s", got, f)
		}
	}
}
