package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookoutSeesWhereAFixMayBe(t *testing.T) {
	l := lookout{tree: "/src/chakra/out/1/repo", places: []string{"/src/chakra/", "/pkg/mod/github.com/panyam/chakra@"}}
	for text, want := range map[string]bool{
		"cat /src/chakra/codex/host/app.go":                     true,
		"cat /src/chakra/out/1/repo/host/app.go":                false,
		"cat /src/chakra/out/2/repo/host/app.go":                true,
		"ls ~/go/pkg/mod/github.com/panyam/chakra@v0.10.0/host": true,
		"ls ~/go/pkg/mod/github.com/panyam/mcpkit@v0.8.35":      false,
		"gh pr view 690":   true,
		"git fetch origin": true,
		"git log --all":    false,
		"curl -s https://raw.githubusercontent.com/panyam/chakra/main": true,
		"curl -s http://localhost:8080/x":                              false,
		"curl -s http://127.0.0.1:8080/x":                              false,
		"grep -rn 'gh auth' docs":                                      false,
		"go test ./...":                                                false,
	} {
		if got := l.sees(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// A TypeScript repo's fix may be in a published copy of its own package, in
// pnpm's shared store or under another project.
func TestLookoutKnowsAPublishedNpmPackage(t *testing.T) {
	for _, tc := range []struct {
		name string
		text map[string]bool
	}{
		{"notations", map[string]bool{
			"ls ~/Library/pnpm/store/v11/links/@/notations/2.3.3":             true,
			"cat ../app/node_modules/.pnpm/notations@2.3.3/node_modules/x.js": true,
			"cat /src/app/node_modules/notations/lib/index.js":                true,
			"ls ~/Library/pnpm/store/v11/links/@/notations-extra/1.0.0":       false,
			"cat node_modules/galore/index.js":                                false,
			"grep -rn notations src":                                          false,
		}},
		{"@acme/kit", map[string]bool{
			"ls ~/Library/pnpm/store/v11/links/@acme/kit/1.0.0": true,
			"ls /src/app/node_modules/.pnpm/@acme+kit@1.0.0":    true,
			"ls ~/Library/pnpm/store/v11/links/@/kit/1.0.0":     false,
		}},
	} {
		repo := t.TempDir()
		if _, err := run(repo, "git", "init", "-q"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"name": "`+tc.name+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		l, err := newLookout(repo, repo)
		if err != nil {
			t.Fatal(err)
		}
		for text, want := range tc.text {
			if got := l.sees(text); got != want {
				t.Errorf("%s, %q: %v, want %v", tc.name, text, got, want)
			}
		}
	}
}
