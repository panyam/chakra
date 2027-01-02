// Package files edits text by anchoring to the content being replaced, so an
// edit built against a stale view of a file fails instead of applying.
//
// Imagine an agent reads a file, decides on a change, and writes it back. In
// between, the file changed underneath. A formatter ran, a sibling tool wrote
// it, or the user saved in their editor. An edit addressed by line number
// applies anyway and silently discards that change. Nothing reports it,
// because nothing noticed. This package exists to prevent that failure.
//
// Two mechanisms answer two different questions. An anchor is the exact text
// being replaced. It says WHERE a change goes, and it survives the line
// numbers moving. A content hash says WHETHER the file is still the one the
// caller looked at. Neither substitutes for the other. An anchor can still
// match uniquely in a file that was reformatted underneath, and that is
// precisely the case where applying it is wrong. A hash cannot locate
// anything.
//
// Nothing here is specific to code. It needs a filesystem and text, not a
// language, so a data file, a prose draft, and a source file are the same
// problem to it.
package files

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// The conditions under which an edit refuses to apply. They are separate
// sentinels rather than one generic failure, because the caller answers each
// one differently. A stale file wants re-reading, an ambiguous anchor wants
// more surrounding context, and a missing anchor means the assumed text was
// never there.
//
// Errors wrap these with the specifics, so match with errors.Is and read the
// message for which hunk and how many matches.
var (
	// errStale means the content did not match ExpectHash. The file changed
	// after the caller read it, so every anchor in the edit was written
	// against a view that no longer exists.
	errStale = errors.New("file changed since it was read")

	// errAnchorNotFound means a hunk's Old text does not appear at all.
	errAnchorNotFound = errors.New("anchor not found")

	// errAnchorAmbiguous means a hunk's Old text appears more than once, so
	// there is no single place the edit belongs. The fix is to extend the
	// anchor with surrounding lines until it is unique, never to pick one.
	errAnchorAmbiguous = errors.New("anchor is not unique")

	// errOverlap means two hunks matched regions that share characters, so
	// their replacements would contradict each other.
	errOverlap = errors.New("hunks overlap")

	// errEmptyAnchor means a hunk has no Old text. An empty anchor matches at
	// every position rather than none, so it is rejected as malformed instead
	// of being reported as ambiguous.
	errEmptyAnchor = errors.New("hunk has an empty anchor")

	// errNoHunks means an edit carried no hunks. Applying it would be a
	// no-op. More likely the caller built the edit wrong than meant to change
	// nothing.
	errNoHunks = errors.New("edit has no hunks")
)

// hunk is one change. Old finds it by the exact text it replaces. From and To,
// After, or Before find it by whole lines, so the model doesn't repeat text it
// isn't changing (#609). A hunk uses one of these ways.
type hunk struct {
	// Old is the exact text to replace. It must appear exactly once in the
	// content. Matching is byte-exact: no whitespace normalization, no fuzzy
	// or nearest match. Approximate matching produces silently wrong edits,
	// and this package exists to prevent those. So if a caller's anchor does
	// not match, the caller gets an error and a chance to look again.
	Old string

	// New is what replaces Old. Empty deletes the anchored text. In a hunk
	// that works on whole lines, New is whole lines too, and a newline at its
	// end makes no difference.
	New string

	// From and To replace a range of lines without repeating the lines
	// between them. From is the range's first line, or its first few, and must
	// appear once in the content. To is its last line or lines. The range ends
	// at the first To below From. To equal to From means just those lines.
	From, To string

	// After and Before insert New below or above the lines they hold, which
	// must appear once. The anchor lines don't change.
	After, Before string
}

// insertsNothing is true for an insert with no text. gpt-5.5 puts one beside
// real edits now and then. It changes nothing, and the other edits still apply.
func (h hunk) insertsNothing() bool {
	return h.New == "" && (h.After != "" || h.Before != "")
}

// span is where a hunk applies: src[start:end] becomes replace.
type span struct {
	start, end int
	replace    string
	// lo and hi bound the text the hunk was written against, src[lo:hi]. For
	// an insert that is the line it goes beside, which start and end leave out.
	lo, hi int
}

// locate finds the hunk's place in src.
func (h hunk) locate(src string) (span, error) {
	switch {
	case h.From != "":
		from, err := findLines(src, h.From)
		if err != nil {
			return span{}, err
		}
		end := from.end
		if trimNewline(h.To) != trimNewline(h.From) {
			to := nextLines(src, h.To, from.end)
			if to == nil {
				return span{}, fmt.Errorf("%w: no whole line below `from` matches `to` %s", errAnchorNotFound, quote(h.To))
			}
			end = to.end
		}
		if h.New == "" {
			// The lines go, and so does the newline after them.
			if end < len(src) {
				end++
			}
			return span{start: from.start, end: end, lo: from.start, hi: end}, nil
		}
		return span{start: from.start, end: end, replace: trimNewline(h.New), lo: from.start, hi: end}, nil

	case h.insertsNothing():
		return span{}, nil

	case h.After != "":
		at, err := findLines(src, h.After)
		if err != nil {
			return span{}, err
		}
		if at.end == len(src) {
			return span{start: at.end, end: at.end, replace: "\n" + trimNewline(h.New), lo: at.start, hi: at.end}, nil
		}
		return span{start: at.end + 1, end: at.end + 1, replace: trimNewline(h.New) + "\n", lo: at.start, hi: at.end + 1}, nil

	case h.Before != "":
		at, err := findLines(src, h.Before)
		if err != nil {
			return span{}, err
		}
		return span{start: at.start, end: at.start, replace: trimNewline(h.New) + "\n", lo: at.start, hi: at.end}, nil
	}

	if h.Old == "" {
		return span{}, errEmptyAnchor
	}
	switch n := strings.Count(src, h.Old); {
	case n == 0:
		return span{}, fmt.Errorf("%w: %s", errAnchorNotFound, quote(h.Old))
	case n > 1:
		return span{}, fmt.Errorf("%w: %s matches %d places; extend it until it matches one", errAnchorAmbiguous, quote(h.Old), n)
	}
	start := strings.Index(src, h.Old)
	return span{start: start, end: start + len(h.Old), replace: h.New, lo: start, hi: start + len(h.Old)}, nil
}

// findLines finds the one place where want is whole lines of src. The span
// leaves out the last line's newline.
func findLines(src, want string) (span, error) {
	var found []span
	for at := nextLines(src, want, 0); at != nil; at = nextLines(src, want, at.start+1) {
		found = append(found, *at)
	}
	switch {
	case len(found) == 0 && strings.Contains(src, trimNewline(want)):
		return span{}, fmt.Errorf("%w: %s is only part of a line; give the whole line, with its indentation", errAnchorNotFound, quote(want))
	case len(found) == 0:
		return span{}, fmt.Errorf("%w: %s", errAnchorNotFound, quote(want))
	case len(found) > 1:
		return span{}, fmt.Errorf("%w: %s matches %d places; add the next line until it matches one", errAnchorAmbiguous, quote(want), len(found))
	}
	return found[0], nil
}

// nextLines finds the first place at or after pos where want is whole lines of
// src, or returns nil.
func nextLines(src, want string, pos int) *span {
	want = trimNewline(want)
	for pos <= len(src) {
		i := strings.Index(src[pos:], want)
		if i < 0 {
			return nil
		}
		start, end := pos+i, pos+i+len(want)
		if (start == 0 || src[start-1] == '\n') && (end == len(src) || src[end] == '\n') {
			return &span{start: start, end: end}
		}
		pos = start + 1
	}
	return nil
}

func trimNewline(s string) string { return strings.TrimSuffix(s, "\n") }

// edit is a set of hunks applied to one file's content as a single unit.
type edit struct {
	// ExpectHash is the Hash of the content that the caller wrote this edit
	// against. Empty skips the check. That is right only when the caller has
	// some other guarantee that nothing changed in between. Without such a
	// guarantee, an edit can still apply cleanly to a file it was never meant
	// for.
	ExpectHash string

	// Hunks are applied together or not at all. Each anchor is matched
	// against the original content rather than against the result of earlier
	// hunks, so listing them in another order does not change the outcome. Two
	// inserts at the same place are the exception, and go in as listed.
	Hunks []hunk
}

// Apply returns src with every hunk applied, or an error and no partial result.
//
// All or nothing, and order-independent. Every anchor is resolved against the
// original src before anything is spliced. So a hunk cannot match text that an
// earlier hunk introduced, and a failure on the last hunk leaves the caller
// exactly where it started. Both properties have one reason. The caller wrote
// all these hunks while looking at one version of the content, so the hunks
// should be interpreted against that version.
func (e edit) Apply(src string) (string, error) {
	out, _, err := e.apply(src)
	return out, err
}

// apply is Apply, and also returns where each hunk went, in the order of Hunks.
func (e edit) apply(src string) (string, []span, error) {
	if e.ExpectHash != "" {
		if got := Hash(src); got != e.ExpectHash {
			return "", nil, fmt.Errorf("%w: expected %s, found %s; re-read it before editing", errStale, e.ExpectHash, got)
		}
	}
	placed, err := place(src, e.Hunks)
	if err != nil {
		return "", nil, err
	}
	return splice(src, placed), placed, nil
}

// place finds where each hunk goes in src, in the order of hunks. It fails when
// one has no place, or when two cover the same text.
func place(src string, hunks []hunk) ([]span, error) {
	if len(hunks) == 0 {
		return nil, errNoHunks
	}
	placed := make([]span, 0, len(hunks))
	for i, h := range hunks {
		sp, err := h.locate(src)
		if err != nil {
			return nil, fmt.Errorf("hunk %d: %w", i, err)
		}
		placed = append(placed, sp)
	}
	spans := inOrder(placed)
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return nil, fmt.Errorf("%w: two hunks both cover offset %d", errOverlap, spans[i].start)
		}
	}
	return placed, nil
}

// inOrder sorts spans by place. An insert goes before a replacement that starts
// at the same place.
func inOrder(placed []span) []span {
	spans := slices.Clone(placed)
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	return spans
}

// splice puts each span's text into src.
func splice(src string, placed []span) string {
	var b strings.Builder
	prev := 0
	for _, s := range inOrder(placed) {
		b.WriteString(src[prev:s.start])
		b.WriteString(s.replace)
		prev = s.end
	}
	b.WriteString(src[prev:])
	return b.String()
}

// quote renders an anchor for an error message, shortened so a hunk spanning
// half the file does not bury the rest of the message.
func quote(s string) string {
	const max = 60
	if len(s) > max {
		s = s[:max] + "..."
	}
	return fmt.Sprintf("%q", s)
}
