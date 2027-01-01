package files

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func newRangeSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewSource(Config{Roots: []string{root}, EditTools: []string{EditRanges}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, root
}

func TestEmptyInsertLeavesTheOtherEdits(t *testing.T) {
	s, root := newRangeSource(t)
	p := write(t, root, "a.txt", "a\nb\n")
	text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash("a\nb\n"), "edits": []any{
		map[string]any{"after": "a", "new": ""},
		map[string]any{"old": "b", "new": "B"},
	}})
	got, _ := os.ReadFile(p)
	if isErr || string(got) != "a\nB\n" || !strings.Contains(text, "edit 1 inserted nothing") {
		t.Errorf("isErr=%v file=%q result:\n%s", isErr, got, text)
	}
}

// TestRangesAreOffByDefault keeps the default tool as it was: deepseek-chat
// misuses the extra keys when it is offered them (#609).
func TestRangesAreOffByDefault(t *testing.T) {
	keys := func(tools []string) (string, string) {
		e, err := New(Config{Roots: []string{t.TempDir()}, EditTools: tools})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range e.src.defs {
			if d.Name == "edit_file" {
				b, _ := json.Marshal(d)
				return string(b), e.PromptSections()[0].Section(context.Background())
			}
		}
		t.Fatal("no edit_file")
		return "", ""
	}
	for _, tools := range [][]string{nil, {"edit_file"}} {
		if def, prompt := keys(tools); strings.Contains(def, `"from"`) || strings.Contains(prompt, "`from`") {
			t.Errorf("EditTools %v offers ranges", tools)
		}
	}
	if def, prompt := keys([]string{EditRanges, PatchTool}); !strings.Contains(def, `"from"`) || !strings.Contains(prompt, "`from`") {
		t.Error("edit_ranges doesn't offer ranges")
	}

	s, root := newTestSource(t)
	write(t, root, "a.txt", "a\n")
	if text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash("a\n"), "edits": []any{map[string]any{"after": "a", "new": "b"}}}); !isErr {
		t.Errorf("the default tool took an insert: %s", text)
	}
}

func TestEditFileTakesARangeAndAnInsert(t *testing.T) {
	s, root := newRangeSource(t)
	p := write(t, root, "a.go", linesSrc)
	text, isErr := call(t, s, "edit_file", map[string]any{
		"path": "a.go", "expect_hash": Hash(linesSrc),
		"edits": []any{
			map[string]any{"from": "func load() error {", "to": "}", "new": "func load() error { return nil }"},
			map[string]any{"after": "import (", "new": "\t\"errors\"", "old": "", "from": nil},
		},
	})
	if isErr {
		t.Fatal(text)
	}
	want := strings.Replace(linesSrc, "func load() error {\n\tif a {\n\t\tone()\n\t}\n\treturn nil\n}", "func load() error { return nil }", 1)
	want = strings.Replace(want, "import (\n", "import (\n\t\"errors\"\n", 1)
	if got, _ := os.ReadFile(p); string(got) != want {
		t.Errorf("file is:\n%s", got)
	}
	if !strings.Contains(text, `edit 1 replaced old lines 7-12; the next line is ""`) || strings.Contains(text, "edit 2") {
		t.Errorf("the result should say what the range replaced:\n%s", text)
	}
	if !strings.Contains(text, "hash: "+Hash(want)) {
		t.Errorf("no new hash in:\n%s", text)
	}
}

func TestEditFileRefusesAnUnclearPlace(t *testing.T) {
	s, root := newRangeSource(t)
	p := write(t, root, "a.go", linesSrc)
	for name, tc := range map[string]struct {
		edit map[string]any
		says string
	}{
		"from alone":       {map[string]any{"from": "import (", "new": "x"}, "no `to`"},
		"to alone":         {map[string]any{"to": "}", "new": "x"}, "no `from`"},
		"two places":       {map[string]any{"old": "load", "after": "import (", "new": "x"}, "`old` and `after`"},
		"a range and more": {map[string]any{"from": "import (", "to": ")", "before": ")", "new": "x"}, "`before`"},
		"no place":         {map[string]any{"new": "x"}, "no place"},
		"not a string":     {map[string]any{"after": 7, "new": "x"}, "non-string `after`"},
	} {
		t.Run(name, func(t *testing.T) {
			text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.go", "expect_hash": Hash(linesSrc), "edits": []any{tc.edit}})
			if !isErr || !strings.Contains(text, tc.says) {
				t.Errorf("isErr=%v, %q doesn't say %q", isErr, text, tc.says)
			}
		})
	}
	if got, _ := os.ReadFile(p); string(got) != linesSrc {
		t.Error("a refused edit changed the file")
	}
}

func TestApprovalShowsEveryLineOfARange(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", linesSrc)
	e, err := New(Config{Roots: []string{dir}, EditTools: []string{EditRanges}})
	if err != nil {
		t.Fatal(err)
	}
	info := func(edits string) agent.ToolCallInfo {
		return agent.ToolCallInfo{Call: agent.ToolCall{Name: "edit_file", Args: core.NewRawJSON(json.RawMessage(
			`{"path":"a.go","expect_hash":"` + Hash(linesSrc) + `","edits":[` + edits + `]}`))}}
	}
	ranged := `{"from":"func load() error {","to":"}","new":"// gone"}`
	insert := `{"after":"import (","new":"\t\"errors\""}`
	above := `{"before":"func save() error {","new":"// save saves."}`

	shown, ok := e.renderEditApproval(context.Background(), info(ranged))
	if !ok || !strings.Contains(shown, "  - \t\tone()\n") || !strings.Contains(shown, "  + // gone\n") {
		t.Errorf("the prompt leaves out lines the edit removes:\n%s", shown)
	}
	shown, _ = e.renderEditApproval(context.Background(), info(insert+","+above))
	if !strings.Contains(shown, "    import (\n  + \t\"errors\"\n") || !strings.Contains(shown, "  + // save saves.\n    func save() error {\n") || strings.Contains(shown, "  - ") {
		t.Errorf("an insert should show its anchor as unchanged:\n%s", shown)
	}
	shown, _ = e.renderEditApproval(context.Background(), info(`{"from":"func nope() {","to":"}","new":"x"}`))
	if !strings.Contains(shown, "  - func nope() {\n  - …\n  - }\n") {
		t.Errorf("a range that isn't in the file should show its ends:\n%s", shown)
	}
	stale := info(ranged)
	write(t, dir, "a.go", strings.Replace(linesSrc, "one()", "two()", 1))
	if shown, _ = e.renderEditApproval(context.Background(), stale); strings.Contains(shown, "two()") {
		t.Errorf("the prompt shows lines the model never read:\n%s", shown)
	}
	write(t, dir, "a.go", linesSrc)

	var seen core.ElicitationRequest
	c, err := e.ApprovalChoosers()[0](context.Background(), info(ranged+","+insert),
		answering("accept", map[string]any{"change_1": true, "change_2": false}, &seen))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen.Message, "  - \t\tone()\n") {
		t.Errorf("the form leaves out lines the edit removes:\n%s", seen.Message)
	}
	if args := string(c.Args.Raw()); !strings.Contains(args, `"from":"func load() error {"`) || strings.Contains(args, `"after"`) {
		t.Errorf("args = %s, want only the range", args)
	}
}
