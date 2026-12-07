package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// chunkImport matches a relative chunk import in an esbuild bundle, static
// or dynamic, such as from"./chunk-QBEXZTSS.js" or import("./x.js").
var chunkImport = regexp.MustCompile(`["'](\./[A-Za-z0-9_.-]+\.js)["']`)

// A rebuild names its chunks by content hash. A commit that stages only the
// changed files leaves the new chunks out, and the page fails to load them
// in the browser while go build and the unit tests still pass.
func TestEveryBundleChunkImportIsEmbedded(t *testing.T) {
	static := staticAssets()
	files, err := fs.Glob(static, "*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no bundles in static/: %v", err)
	}
	for _, f := range files {
		body, err := fs.ReadFile(static, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range chunkImport.FindAllStringSubmatch(string(body), -1) {
			name := strings.TrimPrefix(m[1], "./")
			if _, err := fs.Stat(static, name); err != nil {
				t.Errorf("%s imports %s, which static/ doesn't have; rebuild with `pnpm run build` in surfaces/web/web and commit every file it writes", f, name)
			}
		}
	}
}
