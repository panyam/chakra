package files

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// onConnections builds the extension for a session whose connections are
// gpt, on ranges, codex, on patches, and plain, with no setting of its own.
func onConnections(t *testing.T, workspace []string) (e *Extension, root string, use func(string)) {
	t.Helper()
	root = t.TempDir()
	e, err := New(Config{Roots: []string{root}, EditTools: workspace})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.src.Close() })
	active := "plain"
	err = e.SetConnections(map[string]host.ConnectionConfig{
		"gpt": {EditTools: []string{EditRanges}}, "codex": {EditTools: []string{PatchTool}}, "plain": {},
	}, func() string { return active })
	if err != nil {
		t.Fatal(err)
	}
	return e, root, func(name string) { active = name }
}

// editsOffered is the edit tools among defs, with edit_file as edit_ranges
// when it takes ranges.
func editsOffered(defs []core.ToolDef) string {
	var out []string
	for _, d := range defs {
		switch b, _ := json.Marshal(d.InputSchema); {
		case d.Name == "edit_file" && strings.Contains(string(b), `"from"`):
			out = append(out, EditRanges)
		case d.Name == "edit_file" || d.Name == PatchTool:
			out = append(out, d.Name)
		}
	}
	return strings.Join(out, ",")
}

func TestAConnectionsEditToolsWinOverTheWorkspaces(t *testing.T) {
	for _, tc := range []struct {
		workspace []string
		want      map[string]string
	}{
		{nil, map[string]string{"gpt": "edit_ranges", "codex": "apply_patch", "plain": "edit_file,apply_patch"}},
		{[]string{"edit_file"}, map[string]string{"gpt": "edit_ranges", "codex": "apply_patch", "plain": "edit_file"}},
		{[]string{PatchTool}, map[string]string{"gpt": "edit_ranges", "codex": "apply_patch", "plain": "apply_patch"}},
	} {
		e, _, use := onConnections(t, tc.workspace)
		listed, _ := e.src.Tools(context.Background())
		for conn, want := range tc.want {
			got := e.ToolsFor(conn, listed)
			if editsOffered(got) != want {
				t.Errorf("workspace %v: %s is offered %s, want %s", tc.workspace, conn, editsOffered(got), want)
			}
			if got[0].Name != "read_file" {
				t.Errorf("%s lost read_file", conn)
			}
			use(conn)
			prompt := e.PromptSections()[0].Section(context.Background())
			for text, tool := range map[string]string{"`from` and `to`": EditRanges, "Each edit replaces an exact snippet": "edit_file", "apply_patch changes": PatchTool} {
				if strings.Contains(prompt, text) != strings.Contains(","+want+",", ","+tool+",") {
					t.Errorf("workspace %v: %s is offered %s, and the prompt has %q = %v", tc.workspace, conn, want, text, strings.Contains(prompt, text))
				}
			}
		}
	}
}

func TestToolsForKeepsAWrappersMarks(t *testing.T) {
	e, _, _ := onConnections(t, nil)
	listed, _ := e.src.Tools(context.Background())
	for i := range listed {
		listed[i].Annotations = map[string]any{"destructiveHint": false}
	}
	for _, d := range e.ToolsFor("gpt", listed) {
		if d.Annotations["destructiveHint"] != false {
			t.Errorf("%s lost its annotation", d.Name)
		}
	}
}

func TestEditFileTakesEachConnectionsForm(t *testing.T) {
	e, root, _ := onConnections(t, nil)
	p := write(t, root, "a.txt", "a\nb\n")
	args := func(edit map[string]any) map[string]any {
		b, _ := os.ReadFile(p)
		return map[string]any{"path": "a.txt", "expect_hash": Hash(string(b)), "edits": []any{edit}}
	}
	if text, isErr := call(t, e.src, "edit_file", args(map[string]any{"after": "a", "new": "x"})); isErr {
		t.Fatal(text)
	}
	if text, isErr := call(t, e.src, "edit_file", args(map[string]any{"old": "b", "new": "B"})); isErr {
		t.Fatal(text)
	}
	if got, _ := os.ReadFile(p); string(got) != "a\nx\nB\n" {
		t.Errorf("file = %q", got)
	}
	// A model that was never offered from and to isn't told about them.
	if text, isErr := call(t, e.src, "edit_file", args(map[string]any{"new": "B"})); !isErr || !strings.Contains(text, "has no `old` string") {
		t.Errorf("isErr=%v: %s", isErr, text)
	}
}

func TestABadEditToolOnAConnectionIsAnError(t *testing.T) {
	for _, tools := range [][]string{{"edit_rangs"}, {}} {
		e, err := New(Config{Roots: []string{t.TempDir()}})
		if err != nil {
			t.Fatal(err)
		}
		err = e.SetConnections(map[string]host.ConnectionConfig{"gpt": {EditTools: tools}}, func() string { return "gpt" })
		if err == nil || !strings.Contains(err.Error(), `connection "gpt"`) {
			t.Errorf("EditTools %v: err = %v", tools, err)
		}
	}
}

func TestConnectionsWithoutEditToolsChangeNothing(t *testing.T) {
	plain, err := New(Config{Roots: []string{t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(plain.src.defs)
	if err := plain.SetConnections(map[string]host.ConnectionConfig{"a": {}}, func() string { return "a" }); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(plain.ToolsFor("a", plain.src.defs))
	if string(before) != string(after) {
		t.Errorf("tools changed:\n%s\n%s", before, after)
	}
}
