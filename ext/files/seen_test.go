package files

import (
	"slices"
	"testing"
)

func texts(versions []fileVersion) []string {
	var out []string
	for _, v := range versions {
		out = append(out, v.text)
	}
	return out
}

func TestSeenTextsSince(t *testing.T) {
	s := newSeenTexts()
	for _, text := range []string{"one", "two", "two", "three"} {
		s.add("/a", text, byOthers)
	}
	got, ok := s.since("/a", Hash("two"))
	if !ok || !slices.Equal(texts(got), []string{"two", "three"}) {
		t.Errorf("since two = %q, %v", texts(got), ok)
	}
	if _, ok := s.since("/a", Hash("never")); ok {
		t.Error("a text nobody saw has no history")
	}
	if _, ok := s.since("/b", Hash("two")); ok {
		t.Error("one file's text answered for another file")
	}
	s.remove("/a")
	if _, ok := s.since("/a", Hash("two")); ok || s.size != 0 {
		t.Errorf("a removed file is still held, size %d", s.size)
	}
}

// Undo brings an old text back. An agent that reads it then has the current
// version, not the first one.
func TestSeenTextsTakesTheNewestOfTwoEqualTexts(t *testing.T) {
	s := newSeenTexts()
	for _, text := range []string{"one", "two", "one"} {
		s.add("/a", text, byOthers)
	}
	if got, _ := s.since("/a", Hash("one")); len(got) != 1 {
		t.Errorf("since one = %q, want the current version alone", texts(got))
	}
}

func TestSeenTextsStaysInsideItsLimits(t *testing.T) {
	s := newSeenTexts()
	s.maxVersions, s.maxSize = 2, 10
	for _, text := range []string{"11", "22", "33"} {
		s.add("/a", text, byOthers)
	}
	if _, ok := s.since("/a", Hash("11")); ok {
		t.Error("the oldest version should be gone")
	}
	s.add("/b", "4444", byOthers)
	s.add("/a", "33", byOthers) // used again, so /b is now the older one
	s.add("/c", "5555", byOthers)
	if got := s.paths(); !slices.Equal(got, []string{"/a", "/c"}) {
		t.Errorf("held %v, want /a and /c", got)
	}
	s.add("/huge", "a text over the limit", byOthers)
	if s.size > s.maxSize {
		t.Errorf("holds %d bytes, over the limit of %d", s.size, s.maxSize)
	}
}
