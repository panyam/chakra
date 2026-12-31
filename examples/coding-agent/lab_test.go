package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testLab(t *testing.T, dir string) *Lab {
	t.Helper()
	tr, err := newTree(dir, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	l, err := newLab(ctx, tr, filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.close)
	return l
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const serverSrc = `package main

import (
	"net/http"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		panic("no address")
	}
	http.ListenAndServe(os.Args[1], http.NotFoundHandler())
}
`

// Start waits for the server, reports a panic by its message, and close
// stops what it started.
func TestLabStart(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"go.mod": "module x\n\ngo 1.26\n", "main.go": serverSrc})
	l := testLab(t, dir)
	bin, err := l.Bin("server", ".", ".")
	if err != nil {
		t.Fatal(err)
	}
	addr, err := l.Addr()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Start("http://"+addr+"/", bin, addr); err != nil {
		t.Fatal(err)
	}
	if r, err := l.Get("http://" + addr + "/"); err != nil || r.Status != 404 {
		t.Errorf("Get = %+v, %v", r, err)
	}
	if _, err := l.Start("http://"+addr+"0/", bin); err == nil || err.Error() != "server stopped: panic: no address" {
		t.Errorf("a server that panics: %v", err)
	}
	l.close()
	if r, err := l.Get("http://" + addr + "/"); err == nil {
		t.Errorf("after close the server answers %+v", r)
	}
}

// A probe compiles inside the tree's module and adds no file to it.
func TestLabProbeLeavesTheTreeAlone(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"mod/go.mod":      "module x\n\ngo 1.26\n\nrequire github.com/alicebob/miniredis/v2 v2.0.0\n\nreplace github.com/alicebob/miniredis/v2 => ./fake\n",
		"mod/fake/go.mod": "module github.com/alicebob/miniredis/v2\n\ngo 1.26\n",
		"mod/fake/m.go":   "package miniredis\n\ntype M struct{}\n\nfunc NewMiniRedis() M { return M{} }\n\nfunc (M) StartAddr(string) error { return nil }\n",
	})
	l := testLab(t, dir)
	if _, err := l.Probe("miniredis", "mod"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mod", "specprobe")); !os.IsNotExist(err) {
		t.Errorf("the tree has a specprobe folder: %v", err)
	}
}
