package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

const (
	changesNote = "Files you have seen changed on disk since you last looked. Read those lines before you rely on them. Edits to other lines still work with the hash you have."

	// notedHash is how much of a hash the note prints. It marks the change as
	// told and is too short for expect_hash. The note doesn't show the new
	// text, so its hash must not let write_file replace it.
	notedHash = 6

	maxNotedPlaces = 8
	maxNotedFiles  = 20
)

// note tells the model which files it has seen have changed, or is "".
//
// It gives line numbers and no text. The note is a system message, and a file
// can hold instructions somebody planted.
//
// What the model last saw comes from msgs, as in agent.DocGuard. So a turn that
// is rolled back takes its notes with it. The model is told of the change again
// in the next turn.
func (s *Source) note(msgs []agent.Message) string {
	var files []string
	extra := 0
	for _, path := range s.seen.paths() {
		at := lastSeen(msgs, path, s.seen.history(path))
		if at < 0 {
			continue
		}
		if s.look(path, s.seen.runningNow()) {
			if s.seen.goneNow(path) {
				files = append(files, fmt.Sprintf("\n- %s: deleted", printable(path)))
			}
			continue
		}
		versions := s.seen.history(path)
		if at = lastSeen(msgs, path, versions); at < 0 {
			continue
		}
		changes := othersChanges(versions[at:])
		if len(changes) == 0 {
			continue
		}
		line := fmt.Sprintf("\n- %s (now %s…)", printable(path), versions[len(versions)-1].hash[:notedHash])
		if len(files) < maxNotedFiles {
			line += ": " + places(changes)
		} else {
			extra++
		}
		files = append(files, line)
	}
	if len(files) == 0 {
		return ""
	}
	if extra > 0 {
		files = append(files, "\nThe last files have no line numbers, because too many changed.")
	}
	return changesNote + strings.Join(files, "")
}

// places is where the changes are, such as "line 3; lines 7-9 during your
// `shell` call".
func places(changes []othersChange) string {
	var out []string
	n := 0
	for _, o := range changes {
		var at []string
		for _, c := range o.changes {
			if n++; n <= maxNotedPlaces {
				at = append(at, c.movedTo(o.later).where())
			}
		}
		if len(at) > 0 {
			out = append(out, strings.Join(at, ", ")+o.by.when())
		}
	}
	if n > maxNotedPlaces {
		out = append(out, fmt.Sprintf("and %d more place(s)", n-maxNotedPlaces))
	}
	return strings.Join(out, "; ")
}

// printable quotes a path with a newline or another control character in it,
// since such a name could add lines to a system message.
func printable(path string) string {
	if q := strconv.Quote(path); strings.Contains(q, `\n`) || strings.ContainsFunc(path, func(r rune) bool { return r < ' ' }) {
		return q
	}
	return path
}

// lastSeen is the index of the version of path that msgs last showed the model,
// or -1. Every tool result that shows a file prints its hash, and so does a note.
// The results of one reply's calls arrive together and in no useful order, so
// the newest version in any of them counts.
func lastSeen(msgs []agent.Message, path string, versions []fileVersion) int {
	base := filepath.Base(path)
	best := -1
	for _, m := range slices.Backward(msgs) {
		if best >= 0 && m.Role != agent.RoleTool {
			break
		}
		noted := m.Role == agent.RoleSystem && strings.HasPrefix(m.Text, changesNote)
		if !noted && m.Role != agent.RoleTool || !strings.Contains(m.Text, base) {
			continue
		}
		for i := len(versions) - 1; i > best; i-- {
			if !noted && strings.Contains(m.Text, versions[i].hash) ||
				noted && strings.Contains(m.Text, printable(path)+" (now "+versions[i].hash[:notedHash]) {
				best = i
			}
		}
	}
	return best
}

// look records what the file at path holds now, as changed by by. It reports
// whether the file is missing.
func (s *Source) look(path string, by author) (missing bool) {
	// resolve asks nobody. A file outside the roots was opened with an approval
	// for one read, and that doesn't cover reading it again here.
	wr, rel, err := s.resolve(path)
	if err != nil {
		return false
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	b, err := wr.h.ReadFile(rel)
	if err == nil {
		s.seen.add(path, string(b), by)
	}
	return errors.Is(err, os.ErrNotExist)
}

func (s *Source) lookAll(by author) {
	for _, path := range s.seen.paths() {
		s.look(path, by)
	}
}

// watch is the middleware that says which call a change was made during.
func (s *Source) watch(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
	if info.ReadOnly {
		return next(ctx, info)
	}
	// A MultiSource offers a name that two sources share as id/name.
	name := info.Call.Name[strings.LastIndex(info.Call.Name, "/")+1:]
	s.lookAll(s.seen.runningNow())
	// This package records its own writes, so only what follows them, such as a
	// formatter, is new afterwards.
	if !slices.ContainsFunc(s.defs, func(d core.ToolDef) bool { return d.Name == name }) {
		s.seen.start(name)
		defer s.seen.finish(name)
	}
	res, err := next(ctx, info)
	s.lookAll(author(name))
	return res, err
}
