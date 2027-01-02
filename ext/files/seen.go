package files

import (
	"slices"
	"sync"
)

// A hash says that a file changed, and not how. seenTexts keeps the text behind
// each hash, so an edit written for an older text can be compared with what the
// file holds now (#780).
//
// It is in memory and has a size limit. A text it no longer has is no worse than
// before it existed: the edit is refused, and the agent reads the file again.
type seenTexts struct {
	mu    sync.Mutex
	files map[string]*seenFile
	// size is the bytes of text held, and clock orders the files by last use.
	size  int
	clock int
	// maxSize and maxVersions are fields so that a test can lower them.
	maxSize     int
	maxVersions int
}

const (
	maxSeenSize     = 64 << 20
	maxSeenVersions = 32
)

// seenFile is one file's texts, oldest first. Two in a row always differ.
type seenFile struct {
	versions []fileVersion
	used     int
}

// fileVersion is a text a file had.
type fileVersion struct {
	hash string
	text string
	by   author
}

// author is what changed a file to a version: byAgent, byOthers, or the name of
// the tool that was running. The last two can't say who it was. A developer may
// save a file while a command runs.
type author string

const (
	// byAgent is one of this package's own tools.
	byAgent author = "\x00agent"
	// byOthers is anything that happened between two tool calls.
	byOthers author = ""
)

func newSeenTexts() *seenTexts {
	return &seenTexts{files: map[string]*seenFile{}, maxSize: maxSeenSize, maxVersions: maxSeenVersions}
}

// add records that the file at path now holds text. It does nothing when that
// is the version it has already.
func (s *seenTexts) add(path, text string, by author) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[path]
	if f == nil {
		f = &seenFile{}
		s.files[path] = f
	}
	s.clock++
	f.used = s.clock
	hash := Hash(text)
	if n := len(f.versions); n > 0 && f.versions[n-1].hash == hash {
		return
	}
	f.versions = append(f.versions, fileVersion{hash: hash, text: text, by: by})
	s.size += len(text)
	for len(f.versions) > s.maxVersions {
		s.size -= len(f.versions[0].text)
		f.versions = slices.Delete(f.versions, 0, 1)
	}
	for s.size > s.maxSize {
		s.dropOldest()
	}
}

// dropOldest forgets the file that was used longest ago.
func (s *seenTexts) dropOldest() {
	oldest := ""
	for path, f := range s.files {
		if oldest == "" || f.used < s.files[oldest].used {
			oldest = path
		}
	}
	s.forget(oldest)
}

// forget drops a file's texts. The caller holds mu.
func (s *seenTexts) forget(path string) {
	if f := s.files[path]; f != nil {
		for _, v := range f.versions {
			s.size -= len(v.text)
		}
		delete(s.files, path)
	}
}

// remove drops a file's texts, for a file that is gone.
func (s *seenTexts) remove(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(path)
}

// since returns the version of path with the given hash, and the versions after
// it. ok is false when that text isn't held. A file can return to a text it had
// before, and then the newest one counts.
func (s *seenTexts) since(path, hash string) (versions []fileVersion, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[path]
	if f == nil {
		return nil, false
	}
	for i := len(f.versions) - 1; i >= 0; i-- {
		if f.versions[i].hash == hash {
			return slices.Clone(f.versions[i:]), true
		}
	}
	return nil, false
}

// paths lists the files that have a text, sorted.
func (s *seenTexts) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.files))
	for path := range s.files {
		out = append(out, path)
	}
	slices.Sort(out)
	return out
}
