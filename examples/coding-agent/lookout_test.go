package main

import "testing"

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
