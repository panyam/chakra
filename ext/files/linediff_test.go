package files

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestLineChanges(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		want       []lineChange
	}{
		{"same", "a\nb\n", "a\nb\n", nil},
		{"both empty", "", "", nil},
		{"one line", "a\nb\nc\n", "a\nB\nc\n", []lineChange{{1, 2, 1, 2}}},
		{"insert", "a\nc\n", "a\nb\nc\n", []lineChange{{1, 1, 1, 2}}},
		{"delete", "a\nb\nc\n", "a\nc\n", []lineChange{{1, 2, 1, 1}}},
		{"first and last", "a\nb\nc\n", "A\nb\nC\n", []lineChange{{0, 1, 0, 1}, {2, 3, 2, 3}}},
		{"from empty", "", "a\n", []lineChange{{0, 0, 0, 1}}},
		{"last line gains a newline", "a\nb", "a\nb\n", []lineChange{{1, 2, 1, 2}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lineChanges(splitLines(c.a), splitLines(c.b)); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// Edits rely on two things: the lines outside the changes are the same in both
// texts, and putting the changes into the old text gives the new one.
func TestLineChangesRebuildTheNewText(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	text := func() []string {
		lines := make([]string, r.IntN(12))
		for i := range lines {
			lines[i] = string(rune('a'+r.IntN(4))) + "\n"
		}
		return lines
	}
	for range 5000 {
		a, b := text(), text()
		var got []string
		at := 0
		for _, c := range lineChanges(a, b) {
			if c.aStart < at || c.aStart == c.aEnd && c.bStart == c.bEnd {
				t.Fatalf("%q to %q: bad change %v", a, b, c)
			}
			got = append(got, a[at:c.aStart]...)
			if len(got) != c.bStart {
				t.Fatalf("%q to %q: %v starts at new line %d, want %d", a, b, c, c.bStart, len(got))
			}
			got = append(got, b[c.bStart:c.bEnd]...)
			at = c.aEnd
		}
		got = append(got, a[at:]...)
		if !slices.Equal(got, b) {
			t.Fatalf("%q to %q: rebuilt %q", a, b, got)
		}
	}
}

// A rewrite of a huge file would need a huge table, so it is one change.
func TestLineChangesOfAHugeRewriteIsOneChange(t *testing.T) {
	a := splitLines("same\n" + strings.Repeat("old\n", 5000) + "end\n")
	b := splitLines("same\n" + strings.Repeat("new\n", 5000) + "end\n")
	if got, want := lineChanges(a, b), []lineChange{{1, 5001, 1, 5001}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
