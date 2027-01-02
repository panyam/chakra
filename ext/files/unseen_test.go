package files

import (
	"os"
	"strings"
	"testing"
)

const unseenReport = "Since you read it, this file also changed on disk:\nline 6:\n- six\n+ 6"

// readThenChange gives the agent handSrc, and then changes its last line by
// hand.
func readThenChange(t *testing.T) (s *Source, root, path string) {
	t.Helper()
	s, root = newTestSource(t)
	path = write(t, root, "a.txt", handSrc)
	call(t, s, "read_file", map[string]any{"path": "a.txt"})
	write(t, root, "a.txt", strings.Replace(handSrc, "six\n", "6\n", 1))
	return s, root, path
}

func patch(body string) map[string]any {
	return map[string]any{"input": "*** Begin Patch\n" + body + "*** End Patch"}
}

// A patch gives the new hash, and write_file takes it. So without the change in
// the patch's answer, the write would delete a line the agent never heard of.
func TestPatchListsAChangeByHand(t *testing.T) {
	s, _, p := readThenChange(t)
	edit := patch("*** Update File: a.txt\n@@\n-one\n+1\n two\n")
	text, isErr := call(t, s, PatchTool, edit)
	if isErr || !strings.Contains(text, unseenReport) {
		t.Errorf("patch = %s\nwant it to have\n%s", text, unseenReport)
	}
	if got, want := readFile(t, p), "1\ntwo\nthree\nfour\nfive\n6\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	// Told once is enough.
	text, _ = call(t, s, PatchTool, patch("*** Update File: a.txt\n@@\n-two\n+2\n three\n"))
	if strings.Contains(text, "changed on disk") {
		t.Errorf("the second patch repeats the change:\n%s", text)
	}
}

func TestMovingPatchListsAChangeByHand(t *testing.T) {
	s, _, _ := readThenChange(t)
	text, isErr := call(t, s, PatchTool, patch("*** Update File: a.txt\n*** Move to: b.txt\n@@\n-one\n+1\n two\n"))
	if isErr || !strings.Contains(text, unseenReport) {
		t.Errorf("patch = %s", text)
	}
}

func TestRefusedPatchSaysWhatChanged(t *testing.T) {
	for name, body := range map[string]string{
		"update": "*** Update File: a.txt\n@@\n five\n-six\n+SIX\n",
		"delete": "*** Delete File: a.txt\n",
	} {
		t.Run(name, func(t *testing.T) {
			s, _, p := readThenChange(t)
			text, isErr := call(t, s, PatchTool, patch(body))
			if !isErr || !strings.Contains(text, "a.txt\n"+unseenReport) {
				t.Errorf("patch = %s", text)
			}
			if got := readFile(t, p); !strings.HasSuffix(got, "\n6\n") {
				t.Errorf("file = %q, without the change", got)
			}
		})
	}
}

func TestPatchDeletesAFileOnceTheAgentKnowsTheChange(t *testing.T) {
	s, _, p := readThenChange(t)
	call(t, s, PatchTool, patch("*** Delete File: a.txt\n"))
	if text, isErr := call(t, s, PatchTool, patch("*** Delete File: a.txt\n")); isErr {
		t.Errorf("the second delete was refused: %s", text)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

func TestRefusedWholeFileCallsSayWhatChanged(t *testing.T) {
	for tool, args := range map[string]map[string]any{
		"write_file":  {"path": "a.txt", "expect_hash": Hash(handSrc), "content": "new\n"},
		"delete_file": {"path": "a.txt", "expect_hash": Hash(handSrc)},
	} {
		t.Run(tool, func(t *testing.T) {
			s, _, p := readThenChange(t)
			text, isErr := call(t, s, tool, args)
			if !isErr || !strings.Contains(text, "re-read it") || !strings.Contains(text, unseenReport) {
				t.Errorf("%s = %s", tool, text)
			}
			if got := readFile(t, p); !strings.HasSuffix(got, "\n6\n") {
				t.Errorf("file = %q, without the change", got)
			}
		})
	}
}

// Reading two lines gives the hash of the whole file. That hash covers a change
// in a line the read didn't show.
func TestPartialReadListsAChangeElsewhere(t *testing.T) {
	s, _, _ := readThenChange(t)
	args := map[string]any{"path": "a.txt", "start_line": 1, "end_line": 2}
	text, _ := call(t, s, "read_file", args)
	if !strings.Contains(text, unseenReport+"\n\none\ntwo\n") {
		t.Errorf("read = %s", text)
	}
	if text, _ = call(t, s, "read_file", args); strings.Contains(text, "changed on disk") {
		t.Errorf("the second read repeats the change:\n%s", text)
	}
}
