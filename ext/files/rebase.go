package files

import (
	"fmt"
	"slices"
	"strings"
)

// sinceHash returns the version of the file that hash stands for, and the
// versions after it. current is what the file holds now. It returns errStale
// when that text isn't held, such as after a restart.
func (s *Source) sinceHash(path, current, hash string) ([]fileVersion, error) {
	if Hash(current) == hash {
		return []fileVersion{{hash: hash, text: current}}, nil
	}
	versions, ok := s.seen.since(path, hash)
	if !ok {
		return nil, fmt.Errorf("%w: expected %s, found %s", errStale, hash, Hash(current))
	}
	return versions, nil
}

// changedSince is changeReport for a call that is refused because the file no
// longer has the hash it gave. It is "" when the old text isn't held.
func (s *Source) changedSince(path, current, hash string) string {
	s.seen.add(path, current, s.seen.runningNow())
	versions, err := s.sinceHash(path, current, hash)
	if err != nil {
		return ""
	}
	return changeReport(versions)
}

// rebase moves spans placed in base to the same lines of current. clash lists
// the changes to lines a span was written against, or to the exact place of an
// insert. With a clash the spans aren't moved.
//
// It compares lines rather than looking for each anchor again. Suppose an edit
// replaces everything from one line to another, and somebody changed a line in
// between. Both ends still match, and only the comparison sees that change.
func rebase(base, current string, spans []span) (moved []span, clash []lineChange) {
	if base == current {
		return spans, nil
	}
	a, b := splitLines(base), splitLines(current)
	changes := lineChanges(a, b)
	atA, atB := offsets(a), offsets(b)
	for _, c := range changes {
		start, end := atA[c.aStart], atA[c.aEnd]
		if slices.ContainsFunc(spans, func(s span) bool { return s.touchedBy(start, end) }) {
			clash = append(clash, c)
		}
	}
	if len(clash) > 0 {
		return nil, clash
	}
	moved = slices.Clone(spans)
	for i := range moved {
		shift := 0
		for _, c := range changes {
			if atA[c.aEnd] <= spans[i].start {
				shift = atB[c.bEnd] - atA[c.aEnd]
			}
		}
		moved[i].start += shift
		moved[i].end += shift
		moved[i].lo += shift
		moved[i].hi += shift
	}
	return moved, nil
}

// touchedBy reports whether a change to text[start:end] touches what s was
// written against. start equals end for lines that were inserted there.
func (s span) touchedBy(start, end int) bool {
	if s.lo == s.hi {
		return false // it changes nothing
	}
	if start < end {
		return s.lo < end && start < s.hi
	}
	return s.lo < start && start < s.hi || s.start == s.end && s.start == start
}

// offsets is where each line starts, and then where the last one ends.
func offsets(lines []string) []int {
	out := make([]int, len(lines)+1)
	for i, l := range lines {
		out[i+1] = out[i] + len(l)
	}
	return out
}

// maxReportLines caps how many changed lines one answer shows.
const maxReportLines = 40

// clashReport is the refusal for an edit to lines that changed. It shows those
// lines and gives the new hash, so the agent can send another edit at once.
func clashReport(versions []fileVersion, current string, clash []lineChange) string {
	a, b := splitLines(versions[0].text), splitLines(current)
	var rest []lineChange
	for _, c := range lineChanges(a, b) {
		if !slices.Contains(clash, c) {
			rest = append(rest, c)
		}
	}
	advice := "These changes are newer than your view of the file. Keep them, and write your edit around them."
	if !slices.ContainsFunc(versions[1:], func(v fileVersion) bool { return v.by != byAgent }) {
		advice = "Your own earlier edit made these changes. Write this edit for the lines as they are now."
	}
	var w report
	fmt.Fprintf(&w.b, "not edited. The %v, on lines this edit touches:", errStale)
	w.changes(a, b, clash, nil)
	if len(rest) > 0 {
		w.b.WriteString("\nThese lines changed too:")
		w.changes(a, b, rest, nil)
	}
	w.cut()
	return w.b.String() + "\n" + advice + "\nhash: " + Hash(current)
}

// changeReport lists what others changed in a file, for an answer that gives a
// new hash. versions starts with the one the agent knew and ends with the one
// the hash is for. It is "" when only the agent changed the file.
//
// A hash never travels without the changes that led to it. Otherwise the
// agent's next write would pass the check, and delete a line it never saw.
func changeReport(versions []fileVersion) string {
	var w report
	for _, o := range othersChanges(versions) {
		w.b.WriteString("\nSince you read it, this file also changed on disk" + o.by.when() + ":")
		w.changes(o.before, o.after, o.changes, o.later)
	}
	w.cut()
	return w.b.String()
}

// othersChange is what one author other than the agent changed in a row.
type othersChange struct {
	by            author
	before, after []string
	changes       []lineChange
	// later starts with the version these changes led to.
	later []fileVersion
}

// othersChanges lists what others changed from the first version to the last.
func othersChanges(versions []fileVersion) []othersChange {
	var out []othersChange
	for i := 1; i < len(versions); i++ {
		by := versions[i].by
		if by == byAgent {
			continue
		}
		before := splitLines(versions[i-1].text)
		for i+1 < len(versions) && versions[i+1].by == by {
			i++
		}
		after := splitLines(versions[i].text)
		if changes := lineChanges(before, after); len(changes) > 0 {
			out = append(out, othersChange{by, before, after, changes, versions[i:]})
		}
	}
	return out
}

// when says which call a change was made during. It doesn't say who made it: the
// call may have waited for an approval while a developer saved the file.
func (a author) when() string {
	if a == byOthers {
		return ""
	}
	return fmt.Sprintf(" during your `%s` call", string(a))
}

// report builds a list of changed lines.
type report struct {
	b     strings.Builder
	shown int
	left  int
}

// changes adds changes from a to b, each under its line numbers. Those are the
// numbers in b, or in the last of later when b isn't the newest text.
func (r *report) changes(a, b []string, changes []lineChange, later []fileVersion) {
	for _, c := range changes {
		r.b.WriteString("\n" + c.movedTo(later).where() + ":")
		r.lines("- ", a[c.aStart:c.aEnd])
		r.lines("+ ", b[c.bStart:c.bEnd])
	}
}

func (r *report) lines(mark string, lines []string) {
	for _, l := range lines {
		if r.shown == maxReportLines {
			r.left++
			continue
		}
		r.shown++
		r.b.WriteString("\n" + mark + trimNewline(l))
	}
}

// cut says how many lines were left out.
func (r *report) cut() {
	if r.left > 0 {
		fmt.Fprintf(&r.b, "\n… %d more changed line(s). Read the file to see them.", r.left)
	}
}

// movedTo gives c the line numbers its new text has in the last of versions.
// c's own new text is the first of them.
func (c lineChange) movedTo(versions []fileVersion) lineChange {
	for i := 1; i < len(versions); i++ {
		start, shift := c.bStart, 0
		for _, next := range lineChanges(splitLines(versions[i-1].text), splitLines(versions[i].text)) {
			if next.aEnd <= start {
				shift = next.bEnd - next.aEnd
			}
		}
		c.bStart, c.bEnd = c.bStart+shift, c.bEnd+shift
	}
	return c
}

// where names the lines of the new text, counting from 1. Deleted lines have no
// place in it, so it names the line before them.
func (c lineChange) where() string {
	switch n := c.bEnd - c.bStart; n {
	case 0:
		return fmt.Sprintf("%d line(s) deleted after line %d", c.aEnd-c.aStart, c.bStart)
	case 1:
		return fmt.Sprintf("line %d", c.bStart+1)
	default:
		return fmt.Sprintf("lines %d-%d", c.bStart+1, c.bEnd)
	}
}
