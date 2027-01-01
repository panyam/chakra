package files

import (
	"errors"
	"strings"
	"testing"
)

const linesSrc = `package main

import (
	"fmt"
)

func load() error {
	if a {
		one()
	}
	return nil
}

func save() error {
	return nil
}
`

func TestLineEdits(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		hunks []hunk
		want  string
	}{
		{"a range ends at the first matching line below it", linesSrc,
			[]hunk{{From: "func load() error {", To: "}", New: "func load() error { return nil }"}},
			strings.Replace(linesSrc, "func load() error {\n\tif a {\n\t\tone()\n\t}\n\treturn nil\n}", "func load() error { return nil }", 1)},
		{"to matches with its indentation", linesSrc,
			[]hunk{{From: "\tif a {", To: "\t}", New: "\tone()"}},
			strings.Replace(linesSrc, "\tif a {\n\t\tone()\n\t}", "\tone()", 1)},
		{"from can be several lines", "a\nx\nb\nx\nc\n", []hunk{{From: "b\nx", To: "c", New: "z"}}, "a\nx\nz\n"},
		{"to equal to from is one line", "a\nb\nc\n", []hunk{{From: "b", To: "b", New: "B"}}, "a\nB\nc\n"},
		{"an empty new deletes the lines and their newline", "a\nb\nc\nd\n", []hunk{{From: "b", To: "c"}}, "a\nd\n"},
		{"new may end in a newline", "a\nb\nc\n", []hunk{{From: "b", To: "b", New: "B\n"}}, "a\nB\nc\n"},
		{"anchors may end in a newline", "a\nb\nc\nd\n", []hunk{{From: "b\n", To: "c\n", New: "B"}}, "a\nB\nd\n"},
		{"after", linesSrc, []hunk{{After: "import (", New: "\t\"errors\""}},
			strings.Replace(linesSrc, "import (\n", "import (\n\t\"errors\"\n", 1)},
		{"before", linesSrc, []hunk{{Before: "func save() error {", New: "// save saves.\n"}},
			strings.Replace(linesSrc, "func save", "// save saves.\nfunc save", 1)},
		{"after the last line of a file with no newline at its end", "a\nb", []hunk{{After: "b", New: "c"}}, "a\nb\nc"},
		{"after the last line", "a\nb\n", []hunk{{After: "b", New: "c"}}, "a\nb\nc\n"},
		{"before the first line", "a\nb\n", []hunk{{Before: "a", New: "z"}}, "z\na\nb\n"},
		{"two inserts at one place go in as listed", "a\nb\n", []hunk{{After: "a", New: "1"}, {Before: "b", New: "2"}}, "a\n1\n2\nb\n"},
		{"an insert touching a replaced range", "a\nb\nc\n", []hunk{{From: "b", To: "b", New: "B"}, {After: "a", New: "1"}, {After: "b", New: "2"}}, "a\n1\nB\n2\nc\n"},
		{"line edits beside an exact one", "a\nb c\nd\n", []hunk{{Old: "c", New: "C"}, {After: "a", New: "1"}}, "a\n1\nb C\nd\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := edit{Hunks: tc.hunks}.Apply(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestLineEditRefusals(t *testing.T) {
	cases := []struct {
		name  string
		hunks []hunk
		is    error
		says  string
	}{
		{"from appears twice", []hunk{{From: "\treturn nil", To: "}", New: "x"}}, errAnchorAmbiguous, "2 places"},
		{"after appears twice", []hunk{{After: "}", New: "x"}}, errAnchorAmbiguous, "2 places"},
		{"from is missing", []hunk{{From: "func nope() {", To: "}", New: "x"}}, errAnchorNotFound, "nope"},
		{"from is part of a line", []hunk{{From: "func load()", To: "}", New: "x"}}, errAnchorNotFound, "whole line"},
		{"from lost its indentation", []hunk{{From: "if a {", To: "\t}", New: "x"}}, errAnchorNotFound, "indentation"},
		{"to is only above from", []hunk{{From: "func save() error {", To: "import (", New: "x"}}, errAnchorNotFound, "`to`"},
		{"an insert inside a replaced range", []hunk{{From: "func load() error {", To: "}", New: "x"}, {After: "\tif a {", New: "y"}}, errOverlap, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := edit{Hunks: tc.hunks}.Apply(linesSrc)
			if !errors.Is(err, tc.is) || got != "" {
				t.Fatalf("got %q, %v; want %v", got, err, tc.is)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("error %q doesn't say %q", err, tc.says)
			}
		})
	}
}
