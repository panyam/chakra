package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// rootExt records the RootAdder calls the host makes. A non-nil refuse makes
// AddRoot fail.
type rootExt struct {
	BaseExtension
	name   string
	refuse error
	log    *[]string
	mu     *sync.Mutex
}

func (e *rootExt) Name() string { return e.name }

func (e *rootExt) AddRoot(dir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	*e.log = append(*e.log, e.name+" add "+dir)
	return e.refuse
}

func (e *rootExt) RemoveRoot(dir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	*e.log = append(*e.log, e.name+" remove "+dir)
	return nil
}

func rootExts(refuseSecond error) (*[]string, []Extension) {
	log, mu := &[]string{}, &sync.Mutex{}
	return log, []Extension{
		&rootExt{name: "first", log: log, mu: mu},
		&rootExt{name: "second", refuse: refuseSecond, log: log, mu: mu},
	}
}

func TestAddDirWidensEveryExtensionThenTheServers(t *testing.T) {
	rs := newRootsServer(t)
	a, b := t.TempDir(), t.TempDir()
	log, exts := rootExts(nil)
	app := rootsApp(t, rs, []string{a}, WithExtension(exts...))

	res, err := app.Dispatch(context.Background(), "/add-dir "+b)
	if err != nil {
		t.Fatalf("/add-dir: %v", err)
	}
	if want := []string{"first add " + b, "second add " + b}; !slices.Equal(*log, want) {
		t.Fatalf("extension calls = %q, want %q", *log, want)
	}
	if !strings.Contains(res.Message, b) {
		t.Errorf("message = %q, want it to list %s", res.Message, b)
	}
	if got, want := askRoots(t, app), fileURI(t, a)+"\n"+fileURI(t, b); got != want {
		t.Fatalf("roots/list = %q, want %q", got, want)
	}
}

func TestAddDirUndoesEveryExtensionWhenOneRefuses(t *testing.T) {
	rs := newRootsServer(t)
	a, b := t.TempDir(), t.TempDir()
	log, exts := rootExts(errors.New("no handle"))
	app := rootsApp(t, rs, []string{a}, WithExtension(exts...))

	_, err := app.Dispatch(context.Background(), "/add-dir "+b)
	if err == nil || !strings.Contains(err.Error(), "second") || !strings.Contains(err.Error(), "no handle") {
		t.Fatalf("/add-dir err = %v, want second's refusal", err)
	}
	if want := []string{"first add " + b, "second add " + b, "first remove " + b}; !slices.Equal(*log, want) {
		t.Fatalf("extension calls = %q, want %q", *log, want)
	}
	if got, want := askRoots(t, app), fileURI(t, a); got != want {
		t.Fatalf("roots/list = %q, want %q", got, want)
	}
}

func TestAddDirResolvesARelativePathAgainstTheFirstRoot(t *testing.T) {
	rs := newRootsServer(t)
	a := t.TempDir()
	sub := filepath.Join(a, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	log, exts := rootExts(nil)
	app := rootsApp(t, rs, []string{a}, WithExtension(exts...))

	if _, err := app.Dispatch(context.Background(), "/add-dir sub"); err != nil {
		t.Fatalf("/add-dir sub: %v", err)
	}
	if len(*log) == 0 || (*log)[0] != "first add "+sub {
		t.Fatalf("extension calls = %q, want first add %s", *log, sub)
	}
}

func TestAddDirRefusesWithoutTouchingExtensions(t *testing.T) {
	rs := newRootsServer(t)
	a := t.TempDir()
	file := filepath.Join(a, "f.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	log, exts := rootExts(nil)
	app := rootsApp(t, rs, []string{a}, WithExtension(exts...))

	for _, line := range []string{"/add-dir", "/add-dir " + filepath.Join(a, "missing"), "/add-dir " + file} {
		if _, err := app.Dispatch(context.Background(), line); err == nil {
			t.Errorf("%q succeeded", line)
		}
	}
	if _, err := app.Dispatch(context.Background(), "/add-dir "+a); err != nil {
		t.Errorf("/add-dir of an existing root: %v", err)
	}
	if len(*log) != 0 {
		t.Fatalf("extension calls = %q, want none", *log)
	}
}

func TestAddDirNeedsAHostWithRoots(t *testing.T) {
	rs := newRootsServer(t)
	log, exts := rootExts(nil)
	app := rootsApp(t, rs, nil, WithExtension(exts...))
	if _, err := app.Dispatch(context.Background(), "/add-dir "+t.TempDir()); err == nil {
		t.Fatal("/add-dir on a rootless host succeeded")
	}
	if len(*log) != 0 {
		t.Fatalf("extension calls = %q, want none", *log)
	}
}

// A surface that anyone on the network can reach lists the directories
// /add-dir may add. Without the list, `/add-dir /etc` works from a browser.
func TestAddDirStaysInsideTheAllowedRoots(t *testing.T) {
	a, b, outside := t.TempDir(), t.TempDir(), t.TempDir()
	sub := filepath.Join(b, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(a, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, dir string
		ok        bool
	}{
		{"an allowed directory", b, true},
		{"a directory inside one", sub, true},
		{"a directory outside", outside, false},
		{"the parent of an allowed one", filepath.Dir(b), false},
		{"a link that leaves", link, false},
		{"a relative path that leaves", "../" + filepath.Base(outside), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			log, exts := rootExts(nil)
			app := rootsApp(t, newRootsServer(t), []string{a}, WithExtension(exts...), WithAllowedRoots(a, b))
			_, err := app.Dispatch(context.Background(), "/add-dir "+c.dir)
			if (err == nil) != c.ok {
				t.Fatalf("/add-dir %s: err = %v, want ok = %v", c.dir, err, c.ok)
			}
			if c.ok != (len(*log) > 0) {
				t.Errorf("extension calls = %q", *log)
			}
			if want := map[bool]int{true: 2, false: 1}[c.ok]; len(app.Roots()) != want {
				t.Errorf("roots = %v, want %d", app.Roots(), want)
			}
		})
	}
}
