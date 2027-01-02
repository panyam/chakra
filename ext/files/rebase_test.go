package files

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

const handSrc = "one\ntwo\nthree\nfour\nfive\nsix\n"

// TestEditAfterAChangeByHand covers one edit against one change made by hand.
// An edit runs when the change is somewhere else in the file, and never when
// the change is to the same lines.
func TestEditAfterAChangeByHand(t *testing.T) {
	for _, c := range []struct {
		name string
		// by hand, from and to are replaced in handSrc.
		from, to string
		edit     map[string]any
		// want is the file afterwards. Empty means the edit is refused.
		want string
	}{
		{"below the edit", "six\n", "SIX\n", map[string]any{"old": "one", "new": "1"}, "1\ntwo\nthree\nfour\nfive\nSIX\n"},
		{"above the edit", "one\n", "zero\none\n", map[string]any{"old": "six", "new": "6"}, "zero\none\ntwo\nthree\nfour\nfive\n6\n"},
		{"on the next line", "two\n", "TWO\n", map[string]any{"old": "one\n", "new": "1\n"}, "1\nTWO\nthree\nfour\nfive\nsix\n"},
		{"on the same line", "three\n", "three!\n", map[string]any{"old": "three", "new": "3"}, ""},
		{"deletes the line", "three\n", "", map[string]any{"old": "three", "new": "3"}, ""},
		{"copies the anchor", "six\n", "six\none\n", map[string]any{"old": "one", "new": "1"}, "1\ntwo\nthree\nfour\nfive\nsix\none\n"},
		{"inside a range", "three\n", "three!\n", map[string]any{"from": "two", "to": "four", "new": "x"}, ""},
		{"a line added inside a range", "three\n", "three\nand\n", map[string]any{"from": "two", "to": "four", "new": "x"}, ""},
		{"right after a range", "four\n", "four\nand\n", map[string]any{"from": "two", "to": "four", "new": "x"}, "one\nx\nand\nfive\nsix\n"},
		{"at the same insert", "two\n", "two\nand\n", map[string]any{"after": "two", "new": "x"}, ""},
		{"on the line of an insert", "two\n", "TWO\n", map[string]any{"after": "two", "new": "x"}, ""},
		{"above an insert", "one\n", "zero\none\n", map[string]any{"before": "two", "new": "x"}, "zero\none\nx\ntwo\nthree\nfour\nfive\nsix\n"},
		{"just above an insert before", "one\n", "1\n", map[string]any{"before": "two", "new": "x"}, "1\nx\ntwo\nthree\nfour\nfive\nsix\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, root := newRangesSource(t)
			p := write(t, root, "a.txt", handSrc)
			call(t, s, "read_file", map[string]any{"path": "a.txt"})
			byHand := strings.Replace(handSrc, c.from, c.to, 1)
			write(t, root, "a.txt", byHand)

			text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc), "edits": []any{c.edit}})
			want := c.want
			if want == "" {
				want = byHand
			}
			if isErr != (c.want == "") {
				t.Errorf("refused = %v:\n%s", isErr, text)
			}
			got := readFile(t, p)
			if got != want {
				t.Errorf("file = %q, want %q", got, want)
			}
			if !strings.Contains(text, "hash: "+Hash(got)) {
				t.Errorf("the answer doesn't have the file's hash:\n%s", text)
			}
			for _, line := range strings.Split(strings.TrimSpace(c.to), "\n") {
				if !strings.Contains(c.from, line+"\n") && !strings.Contains(text, "+ "+line) {
					t.Errorf("the answer doesn't show the change %q:\n%s", line, text)
				}
			}
		})
	}
}

func newRangesSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewSource(Config{Roots: []string{root}, EditTools: []string{"edit_file", EditRanges, PatchTool}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, root
}

func TestEditResultShowsTheChange(t *testing.T) {
	s, root := newTestSource(t)
	write(t, root, "a.txt", handSrc)
	call(t, s, "read_file", map[string]any{"path": "a.txt"})
	write(t, root, "a.txt", strings.Replace(handSrc, "six\n", "6\n", 1))

	// The edit adds a line above, so the changed line is now line 7.
	text, _ := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc),
		"edits": []any{map[string]any{"old": "one\n", "new": "one\nand\n"}}})
	if want := "Since you read it, this file also changed on disk:\nline 7:\n- six\n+ 6"; !strings.Contains(text, want) {
		t.Errorf("result = %s\nwant it to have\n%s", text, want)
	}
}

func TestRefusedEditShowsTheLinesAndCanBeSentAgain(t *testing.T) {
	s, root := newTestSource(t)
	p := write(t, root, "a.txt", handSrc)
	call(t, s, "read_file", map[string]any{"path": "a.txt"})
	byHand := "one\ntwo\n3\nfour\nfive\n6\n"
	write(t, root, "a.txt", byHand)

	text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc),
		"edits": []any{map[string]any{"old": "three", "new": "THREE"}}})
	if !isErr {
		t.Fatalf("the edit ran:\n%s", text)
	}
	for _, want := range []string{"on lines this edit touches:\nline 3:\n- three\n+ 3", "These lines changed too:\nline 6:\n- six\n+ 6", "Keep them", "hash: " + Hash(byHand)} {
		if !strings.Contains(text, want) {
			t.Errorf("the refusal leaves out %q:\n%s", want, text)
		}
	}
	text, isErr = call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(byHand),
		"edits": []any{map[string]any{"old": "four", "new": "4"}}})
	if isErr || readFile(t, p) != "one\ntwo\n3\n4\nfive\n6\n" {
		t.Errorf("the next edit failed: %s", text)
	}
}

// One reply can hold two edits to a file, both with the hash from before. They
// run in parallel, and the second used to be refused.
func TestTwoEditsInOneReply(t *testing.T) {
	s, root := newTestSource(t)
	p := write(t, root, "a.txt", handSrc)
	call(t, s, "read_file", map[string]any{"path": "a.txt"})
	var wg sync.WaitGroup
	for _, e := range [][2]string{{"one", "1"}, {"six", "6"}, {"three", "3"}} {
		wg.Go(func() {
			text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc),
				"edits": []any{map[string]any{"old": e[0], "new": e[1]}}})
			if isErr || strings.Contains(text, "changed on disk") {
				t.Errorf("edit %v: %s", e, text)
			}
		})
	}
	wg.Wait()
	if got, want := readFile(t, p), "1\ntwo\n3\nfour\nfive\n6\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	text, isErr := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc),
		"edits": []any{map[string]any{"old": "one", "new": "uno"}}})
	if !isErr || !strings.Contains(text, "Your own earlier edit") {
		t.Errorf("an edit over the agent's own change: %s", text)
	}
}

// A save that lands while the edit is being written must survive it.
func TestReplaceFileRefusesAFileThatMoved(t *testing.T) {
	s, root := newTestSource(t)
	p := write(t, root, "a.txt", "by hand\n")
	if err := s.replaceFile(s.rootList()[0], "a.txt", "old\n", "new\n", 0o644); err != errMoved {
		t.Errorf("err = %v, want errMoved", err)
	}
	if got := readFile(t, p); got != "by hand\n" {
		t.Errorf("file = %q", got)
	}
	if left, _ := os.ReadDir(root); len(left) != 1 {
		t.Errorf("a temp file was left behind: %v", left)
	}
}

func TestLongChangesAreCut(t *testing.T) {
	s, root := newTestSource(t)
	write(t, root, "a.txt", handSrc)
	call(t, s, "read_file", map[string]any{"path": "a.txt"})
	write(t, root, "a.txt", handSrc+strings.Repeat("more\n", 100))
	text, _ := call(t, s, "edit_file", map[string]any{"path": "a.txt", "expect_hash": Hash(handSrc),
		"edits": []any{map[string]any{"old": "one", "new": "1"}}})
	if !strings.Contains(text, "… 60 more changed line(s). Read the file") || strings.Count(text, "+ more") != 40 {
		t.Errorf("result = %s", text)
	}
}

// The prompt still shows what a range removes after a change elsewhere, since
// the edit will run.
func TestApprovalShowsARangeAfterAChangeElsewhere(t *testing.T) {
	root := t.TempDir()
	e, err := New(Config{Roots: []string{root}, EditTools: []string{EditRanges}})
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.txt", handSrc)
	call(t, e.src, "read_file", map[string]any{"path": "a.txt"})
	info := agent.ToolCallInfo{Call: agent.ToolCall{Name: "edit_file", Args: core.NewRawJSON(json.RawMessage(
		`{"path":"a.txt","expect_hash":"` + Hash(handSrc) + `","edits":[{"from":"two","to":"four","new":"x"}]}`))}}
	for _, c := range []struct {
		from, to string
		shows    bool
	}{{"six", "SIX", true}, {"three", "THREE", false}} {
		write(t, root, "a.txt", strings.Replace(handSrc, c.from, c.to, 1))
		shown, ok := e.renderEditApproval(context.Background(), info)
		if !ok || strings.Contains(shown, "  - three\n") != c.shows {
			t.Errorf("after %s became %s, the prompt is\n%s", c.from, c.to, shown)
		}
	}
}
