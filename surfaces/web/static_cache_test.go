package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func getStatic(t *testing.T, name string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/"+name, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	staticHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK && w.Code != http.StatusNotModified {
		t.Fatalf("GET %s: %d", name, w.Code)
	}
	return w
}

// A browser keeps an immutable file for a year. So a file that the page asks
// for by a fixed name must never be one.
func TestOnlyHashedFilesAreKeptForGood(t *testing.T) {
	entries := regexp.MustCompile(`^(app|chakra-chat|dockview|xterm|blocks/mermaid|blocks/highlight)\.(js|css)$`)
	fixed, hashed := 0, 0
	err := fs.WalkDir(staticAssets(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(name, ".map") {
			return err
		}
		kept := strings.Contains(getStatic(t, name).Header().Get("Cache-Control"), "immutable")
		if entries.MatchString(name) {
			fixed++
			if kept {
				t.Errorf("%s has a fixed name, but a browser would never ask for a newer one", name)
			}
			return nil
		}
		hashed++
		if !kept {
			t.Errorf("%s is asked for again on every load", name)
		}
		return nil
	})
	if err != nil || fixed != 6 || hashed == 0 {
		t.Errorf("walked %d fixed and %d hashed files: %v", fixed, hashed, err)
	}
}

func TestStaticFilesAreCompressedAndRevalidated(t *testing.T) {
	plain := getStatic(t, "app.js")
	for _, enc := range []string{"br", "gzip"} {
		w := getStatic(t, "app.js", "Accept-Encoding", enc)
		if w.Header().Get("Content-Encoding") != enc || w.Body.Len()*2 > plain.Body.Len() {
			t.Errorf("%s: Content-Encoding %q, %d of %d bytes", enc, w.Header().Get("Content-Encoding"), w.Body.Len(), plain.Body.Len())
		}
		if v := strings.Join(w.Header().Values("Vary"), ", "); !strings.Contains(v, "Origin") || !strings.Contains(v, "Accept-Encoding") {
			t.Errorf("Vary = %q", v)
		}
		again := getStatic(t, "app.js", "Accept-Encoding", enc, "If-None-Match", w.Header().Get("ETag"))
		if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s: a repeat got %d with %d bytes", enc, again.Code, again.Body.Len())
		}
	}
}
