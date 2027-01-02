package files

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/host"
)

func TestReadOnlyOffersNoWrites(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx, err := New(Config{Roots: []string{dir}, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fx.src.Close()
	// A connection's own edit tools don't bring the writes back.
	conns := map[string]host.ConnectionConfig{"gpt": {EditTools: []string{EditRanges, PatchTool}}}
	if err := fx.SetConnections(conns, func() string { return "gpt" }); err != nil {
		t.Fatal(err)
	}
	defs, _ := fx.src.Tools(context.Background())
	var names []string
	for _, d := range fx.ToolsFor("gpt", defs) {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	if want := []string{"list_files", "read_file", "search_files"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
	prompt := fx.PromptSections()[0].Section(context.Background())
	if strings.Contains(prompt, "edit_file") || !strings.Contains(prompt, "can't change it") {
		t.Errorf("prompt = %q", prompt)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"write_file", map[string]any{"path": "new.txt", "content": "x"}},
		{"delete_file", map[string]any{"path": "note.txt", "expect_hash": Hash("a\n")}},
		{"edit_file", map[string]any{"path": "note.txt", "expect_hash": Hash("a\n"), "edits": []any{map[string]any{"old": "a", "new": "b"}}}},
		{PatchTool, map[string]any{"patch": "*** Begin Patch\n*** Add File: p.txt\n+x\n*** End Patch"}},
	} {
		res, err := fx.src.Call(context.Background(), c.tool, c.args)
		if err != nil || !res.IsError {
			t.Errorf("%s = %+v, %v, want a refusal", c.tool, res, err)
		}
	}
	files, _ := os.ReadDir(dir)
	if b, _ := os.ReadFile(note); string(b) != "a\n" || len(files) != 1 {
		t.Errorf("the workspace changed: %q, %d files", b, len(files))
	}
}
