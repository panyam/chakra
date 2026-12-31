package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// The web view reads the same examples, in surfaces/web/ts/test/content.test.ts.
func TestResultPartsAgreeWithTheWebView(t *testing.T) {
	raw, err := os.ReadFile("../web/ts/test/results.json")
	if err != nil {
		t.Fatal(err)
	}
	type want struct{ Type, Text, Data, Name, URI, Language string }
	var examples []struct {
		Name   string
		Result core.ToolResult
		Parts  []want
	}
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	if len(examples) < 10 {
		t.Fatalf("only %d examples", len(examples))
	}
	for _, ex := range examples {
		got := resultParts(&ex.Result)
		if len(got) != len(ex.Parts) {
			t.Errorf("%s: %d parts, want %d: %+v", ex.Name, len(got), len(ex.Parts), got)
			continue
		}
		for i, p := range got {
			if g := (want{p.kind, p.text, p.data, p.name, p.uri, p.language()}); g != ex.Parts[i] {
				t.Errorf("%s: got %+v, want %+v", ex.Name, g, ex.Parts[i])
			}
		}
	}
}
