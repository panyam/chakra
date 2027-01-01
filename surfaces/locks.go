package surfaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

// LockedFiles is the practice kind behind /lock. The user approves files, such
// as the tests, and the answer passes only while they are as the user saw them.
// It takes no settings.
//
// A workspace that lists it also gets the /lock and /unlock commands, file
// tools that refuse to change a locked file, and a sandbox that keeps one
// read-only. The model has no tool for either command.
const LockedFiles = "locked_files"

const (
	// maxLocked stops a /lock on a whole tree, which would hash it each turn.
	maxLocked = 500
	// maxLockedSize is the largest file /lock takes.
	maxLockedSize = 10 << 20
	// maxKeptText is the largest file whose text is saved. The model gets a
	// larger one's name only, when it has to put the file back.
	maxKeptText = 256 << 10
	// maxShownText caps the text in one report.
	maxShownText = 8000
)

// lockedFile is one file the user approved.
type lockedFile struct {
	// Path is absolute, with its symlinks resolved.
	Path string `json:"path"`
	// Hash is the agent.BlobHash of the content the user approved.
	Hash string `json:"hash"`
	// Kept says the content is in the run's blobs, under Hash.
	Kept bool   `json:"kept,omitempty"`
	text string // the content, when Kept
}

// fileLocks holds a session's locked files.
type fileLocks struct {
	host.BaseExtension
	// headless says nobody can type /lock.
	headless bool
	state    *host.RunState
	announce func(string)

	mu     sync.RWMutex
	roots  []string
	locked []lockedFile // sorted by Path, replaced and never changed in place
	// before is the hash of each locked file that had already changed when the
	// turn started. The user may have done that, so the model isn't told to
	// undo it.
	before map[string]string
	// unreadable says why the saved locks couldn't be loaded.
	unreadable error
}

func newFileLocks(roots []string, headless bool) *fileLocks {
	l := &fileLocks{headless: headless, announce: func(string) {}}
	for _, r := range roots {
		l.roots = append(l.roots, realPath(r))
	}
	return l
}

func (l *fileLocks) Name() string                      { return "locks" }
func (l *fileLocks) SetAnnounce(announce func(string)) { l.announce = announce }
func (l *fileLocks) UseRunState(s *host.RunState)      { l.state = s }

// AddRoot lets /lock take files in a folder that joins mid-session.
func (l *fileLocks) AddRoot(dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.roots = append(slices.Clip(l.roots), realPath(dir))
	return nil
}

// RemoveRoot undoes AddRoot. Files locked in dir stay locked.
func (l *fileLocks) RemoveRoot(dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := slices.Index(l.roots, realPath(dir)); i > 0 {
		l.roots = slices.Delete(slices.Clone(l.roots), i, i+1)
	}
	return nil
}

func (l *fileLocks) files() []lockedFile {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.locked
}

// paths is exec.Config.ReadOnly.
func (l *fileLocks) paths() []string {
	var out []string
	for _, f := range l.files() {
		out = append(out, f.Path)
	}
	return out
}

// show is how a path is written to the user and the model: relative to the
// first root when it is inside.
func (l *fileLocks) show(path string) string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.roots) > 0 {
		if rel, ok := within(l.roots[0], path); ok {
			return rel
		}
	}
	return path
}

func (l *fileLocks) PromptSections() []host.PromptSection {
	return []host.PromptSection{host.PromptSectionFunc(func(context.Context) string {
		var names []string
		for _, f := range l.files() {
			names = append(names, l.show(f.Path))
		}
		text := "## Locked tests\n\nThe user can lock files, such as tests they approved. You can't change, move or delete a locked file. Make the code pass the tests as they are. If a locked test is wrong, say so and stop."
		if !l.headless {
			text += " When you write tests for a change, run them to show that they fail, then stop and ask the user to approve them with /lock. Give the exact command, with every fixture and helper file the tests read. Only the user can lock or unlock."
		}
		if len(names) > 0 {
			text += "\n\nLocked now: " + strings.Join(names, ", ")
		}
		return text
	})}
}

// TurnStart notes which locked files had changed already.
func (l *fileLocks) TurnStart(context.Context) error {
	before := map[string]string{}
	var names []string
	for _, f := range l.files() {
		if now := hashFile(f.Path); now != f.Hash {
			before[f.Path] = now
			names = append(names, l.show(f.Path))
		}
	}
	l.mu.Lock()
	l.before = before
	l.mu.Unlock()
	if len(names) > 0 {
		l.announce(fmt.Sprintf("changed since you locked it: %s. /lock it again to approve the change, or /unlock it", strings.Join(names, ", ")))
	}
	return nil
}

// guard is files.Config.Guard. The one change it allows to a locked file puts
// the approved content back.
func (l *fileLocks) guard(c files.Change) error {
	for _, f := range l.files() {
		if !sameFile(f.Path, c.Path) || !c.Remove && agent.BlobHash([]byte(c.Content)) == f.Hash {
			continue
		}
		return fmt.Errorf("%s is locked. The user approved it as it is, so change the code instead. If the file is wrong, tell the user, who can /unlock it", l.show(f.Path))
	}
	return nil
}

// check is the practice's check. It compares every locked file with what the
// user approved, whichever tool, command or sub-agent changed it.
func (l *fileLocks) check(context.Context, agent.TurnEndInfo) (practice.Result, error) {
	l.mu.RLock()
	before, unreadable := l.before, l.unreadable
	l.mu.RUnlock()
	locked := l.files()
	switch {
	case unreadable != nil:
		return practice.Result{}, unreadable
	case len(locked) == 0 && l.headless:
		return practice.Result{}, errors.New("nothing was locked, so nobody approved the tests")
	}
	var report strings.Builder
	var earlier []string
	for _, f := range locked {
		b, _ := readRegular(f.Path)
		now := ""
		if b != nil {
			now = agent.BlobHash(b)
		}
		if now == f.Hash {
			continue
		}
		if was, ok := before[f.Path]; ok && was == now {
			earlier = append(earlier, l.show(f.Path))
			continue
		}
		fmt.Fprintf(&report, "%s is locked, and this turn changed it.\n%s\n", l.show(f.Path), putBack(f, b))
	}
	if report.Len() > 0 {
		return practice.Result{Report: "Put each file back exactly as the user approved it. The file tools allow that change and no other.\n" + report.String()}, nil
	}
	if len(earlier) > 0 {
		return practice.Result{}, fmt.Errorf("%s changed before this turn, and the user hasn't approved the change", strings.Join(earlier, ", "))
	}
	return practice.Result{OK: true}, nil
}

// putBack says how to restore f from now, which is nil when the file is gone.
// It shows the lines between the first and the last that differ.
func putBack(f lockedFile, now []byte) string {
	if !f.Kept {
		return "It is too big to show here. Its version in git may be the approved one."
	}
	if now == nil {
		return shown("It is gone. Create it again with this text:", f.text)
	}
	want, have := strings.SplitAfter(f.text, "\n"), strings.SplitAfter(string(now), "\n")
	head := 0
	for head < len(want) && head < len(have) && want[head] == have[head] {
		head++
	}
	tail := 0
	for tail < len(want)-head && tail < len(have)-head && want[len(want)-1-tail] == have[len(have)-1-tail] {
		tail++
	}
	gone, added := strings.Join(want[head:len(want)-tail], ""), strings.Join(have[head:len(have)-tail], "")
	switch {
	case added == "":
		return shown(fmt.Sprintf("These lines are missing, from line %d:", head+1), gone)
	case gone == "":
		return shown(fmt.Sprintf("Remove these lines, from line %d:", head+1), added)
	}
	return shown(fmt.Sprintf("From line %d, this text:", head+1), added) + "\n" + shown("has to be this again:", gone)
}

func shown(intro, text string) string {
	if len(text) > maxShownText {
		text = strings.ToValidUTF8(text[:maxShownText], "") + "\n... cut"
	}
	return intro + "\n" + text
}

// Commands are /lock and /unlock.
func (l *fileLocks) Commands() []*host.Command {
	return []*host.Command{
		{Name: "lock", Help: "approve files as they are now, so the agent can't change them: /lock <file, folder or pattern> ... (no argument lists them)", Run: l.runLock},
		{Name: "unlock", Help: "let the agent change locked files again: /unlock <file, folder or pattern> ..., or /unlock all", Run: l.runUnlock},
	}
}

func (l *fileLocks) runLock(ctx context.Context, args string) (host.CmdResult, error) {
	if args == "" {
		return host.CmdResult{Kind: host.CmdMessage, Message: l.list()}, nil
	}
	paths, err := l.match(args)
	if err != nil {
		return host.CmdResult{}, err
	}
	var lines, names []string
	err = l.save(ctx, func(blobs agent.RunBlobs, locked map[string]lockedFile) error {
		for _, p := range paths {
			b, err := readRegular(p)
			if err != nil {
				return fmt.Errorf("can't lock %s: %w", l.show(p), err)
			}
			f := lockedFile{Path: p, Hash: agent.BlobHash(b)}
			if len(b) <= maxKeptText {
				f.Kept, f.text = true, string(b)
				if err := putBlob(ctx, blobs, b); err != nil {
					return err
				}
			}
			verb := "locked"
			if old, ok := locked[p]; ok {
				verb = "still locked"
				if old.Hash != f.Hash {
					verb = "locked again, as it is now"
				}
			}
			locked[p] = f
			names = append(names, l.show(p))
			lines = append(lines, fmt.Sprintf("%s: %s (%d lines)", l.show(p), verb, bytes.Count(b, []byte("\n"))))
		}
		if len(locked) > maxLocked {
			return fmt.Errorf("that makes %d locked files, and the limit is %d", len(locked), maxLocked)
		}
		return nil
	})
	if err != nil {
		return host.CmdResult{}, err
	}
	return host.CmdResult{Kind: host.CmdMessage, Message: strings.Join(lines, "\n"), Changed: "locked: " + summary(names)}, nil
}

func (l *fileLocks) runUnlock(ctx context.Context, args string) (host.CmdResult, error) {
	if args == "" {
		return host.CmdResult{}, errors.New("usage: /unlock <file, folder or pattern> ..., or /unlock all")
	}
	var names []string
	err := l.save(ctx, func(_ agent.RunBlobs, locked map[string]lockedFile) error {
		for _, p := range slices.Sorted(maps.Keys(locked)) {
			if args == "all" || l.named(args, p) {
				names = append(names, l.show(p))
				delete(locked, p)
			}
		}
		if len(names) == 0 && args != "all" {
			return fmt.Errorf("no locked file matches %s", args)
		}
		return nil
	})
	if err != nil {
		return host.CmdResult{}, err
	}
	if len(names) == 0 {
		return host.CmdResult{Kind: host.CmdMessage, Message: "nothing was locked"}, nil
	}
	return host.CmdResult{Kind: host.CmdMessage, Message: "unlocked " + strings.Join(names, ", "), Changed: "unlocked: " + summary(names)}, nil
}

func (l *fileLocks) list() string {
	locked := l.files()
	if len(locked) == 0 {
		return "nothing is locked. /lock <file> approves a file as it is now, and the agent can't change it"
	}
	var lines []string
	for _, f := range locked {
		state := "locked"
		if hashFile(f.Path) != f.Hash {
			state = "CHANGED since you locked it"
		}
		lines = append(lines, l.show(f.Path)+": "+state)
	}
	return strings.Join(lines, "\n")
}

// save changes the locked files and saves them with the session. An error
// leaves them as they were.
func (l *fileLocks) save(ctx context.Context, change func(agent.RunBlobs, map[string]lockedFile) error) error {
	if l.state == nil {
		return errors.New("this session can't keep locks")
	}
	l.mu.RLock()
	old, oldErr := l.locked, l.unreadable
	l.mu.RUnlock()
	set := func(locked []lockedFile, err error) {
		l.mu.Lock()
		l.locked, l.unreadable = locked, err
		l.mu.Unlock()
	}
	err := l.state.Update(ctx, func(blobs agent.RunBlobs) (string, error) {
		locked := map[string]lockedFile{}
		for _, f := range l.files() {
			locked[f.Path] = f
		}
		if err := change(blobs, locked); err != nil {
			return "", err
		}
		var next []lockedFile
		for _, p := range slices.Sorted(maps.Keys(locked)) {
			next = append(next, locked[p])
		}
		if len(next) == 0 {
			set(nil, nil)
			return "", nil
		}
		// The label holds only the list's hash, since listing sessions loads
		// every label.
		b, err := json.Marshal(next)
		if err != nil {
			return "", err
		}
		if err := putBlob(ctx, blobs, b); err != nil {
			return "", err
		}
		set(next, nil)
		return agent.BlobHash(b), nil
	})
	if err != nil {
		set(old, oldErr)
	}
	return err
}

// RestoreRun loads the run's locks. If that fails, no answer counts as
// verified until the user locks the files again.
func (l *fileLocks) RestoreRun(run agent.Run) {
	locked, err := l.load(run)
	if err != nil {
		err = fmt.Errorf("this session's locks can't be read, so /lock the files again: %w", err)
		l.announce(err.Error())
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.locked, l.unreadable, l.before = locked, err, nil
}

func (l *fileLocks) load(run agent.Run) ([]lockedFile, error) {
	hash := l.state.Value(run)
	if hash == "" {
		return nil, nil
	}
	ctx := context.Background()
	blobs := l.state.Blobs(ctx)
	b, err := getBlob(ctx, blobs, hash)
	if err != nil {
		return nil, err
	}
	var locked []lockedFile
	if err := json.Unmarshal(b, &locked); err != nil {
		return nil, err
	}
	for i, f := range locked {
		if !f.Kept {
			continue
		}
		// The hash alone still locks a file whose text is gone.
		text, err := getBlob(ctx, blobs, f.Hash)
		locked[i].Kept, locked[i].text = err == nil, string(text)
	}
	return locked, nil
}

func putBlob(ctx context.Context, b agent.RunBlobs, content []byte) error {
	_, err := b.Store.PutBlob(ctx, agent.PutBlobRequest{RunID: b.RunID, Body: bytes.NewReader(content)})
	return err
}

func getBlob(ctx context.Context, b agent.RunBlobs, hash string) ([]byte, error) {
	resp, err := b.Store.GetBlob(ctx, agent.GetBlobRequest{RunID: b.RunID, Hash: hash})
	if err != nil {
		return nil, err
	}
	if !resp.Found {
		return nil, fmt.Errorf("%s is missing", hash)
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// words splits a command's arguments, and keeps them whole when they name one
// file with a space in it.
func (l *fileLocks) words(args string) []string {
	if _, err := os.Lstat(l.abs(args)); err == nil {
		return []string{args}
	}
	return strings.Fields(args)
}

// abs is where a path the user typed points. A relative one starts at the first
// root.
func (l *fileLocks) abs(p string) string {
	p = agent.ExpandHome(p)
	l.mu.RLock()
	defer l.mu.RUnlock()
	if filepath.IsAbs(p) || len(l.roots) == 0 {
		return filepath.Clean(p)
	}
	return filepath.Join(l.roots[0], p)
}

// match finds the regular files args name. A folder stands for every file below
// it, outside .git.
func (l *fileLocks) match(args string) ([]string, error) {
	found := map[string]bool{}
	for _, word := range l.words(args) {
		at := []string{l.abs(word)}
		if _, err := os.Lstat(at[0]); err != nil {
			if strings.Contains(word, "**") {
				return nil, fmt.Errorf("%s: ** isn't supported. A folder's name locks every file below it", word)
			}
			if at, err = filepath.Glob(at[0]); err != nil {
				return nil, fmt.Errorf("%s: %w", word, err)
			}
		}
		n := len(found)
		for _, p := range at {
			err := filepath.WalkDir(realPath(p), func(p string, d fs.DirEntry, err error) error {
				switch {
				case err != nil:
					return err
				case d.IsDir() && d.Name() == ".git":
					return filepath.SkipDir
				case d.Type().IsRegular():
					found[p] = true
				}
				if len(found) > maxLocked {
					return fmt.Errorf("%s names more than %d files", word, maxLocked)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		if len(found) == n && !slices.ContainsFunc(at, func(p string) bool { return found[realPath(p)] }) {
			return nil, fmt.Errorf("no file matches %s", word)
		}
	}
	l.mu.RLock()
	roots := l.roots
	l.mu.RUnlock()
	paths := slices.Sorted(maps.Keys(found))
	for _, p := range paths {
		if !slices.ContainsFunc(roots, func(r string) bool { _, ok := within(r, p); return ok }) {
			return nil, fmt.Errorf("%s is outside this session's folders", p)
		}
	}
	return paths, nil
}

// named reports whether args name the locked file at path, which may be gone
// from the disk.
func (l *fileLocks) named(args, path string) bool {
	return slices.ContainsFunc(append(strings.Fields(args), args), func(word string) bool {
		p := l.abs(word)
		if _, ok := within(realPath(p), path); ok {
			return true
		}
		ok, _ := filepath.Match(p, path)
		return ok
	})
}

func summary(names []string) string {
	if len(names) > 3 {
		return fmt.Sprintf("%d files", len(names))
	}
	return strings.Join(names, ", ")
}

// within returns path relative to dir, and whether it is inside dir or is dir.
func within(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	return rel, err == nil && filepath.IsLocal(rel)
}

// realPath resolves symlinks in as much of p as exists.
func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	return filepath.Join(realPath(dir), filepath.Base(p))
}

// sameFile reports whether two paths are one file. The second check is for a
// disk that ignores case, where Total_test.go and total_test.go are the same.
func sameFile(locked, p string) bool {
	if locked == realPath(p) {
		return true
	}
	a, err := os.Stat(locked)
	if err != nil {
		return false
	}
	b, err := os.Stat(p)
	return err == nil && os.SameFile(a, b)
}

// readRegular reads a regular file. A symlink is an error, since what it points
// to can change without it.
func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errors.New("it isn't a regular file")
	case info.Size() > maxLockedSize:
		return nil, fmt.Errorf("it is over %d MB", maxLockedSize>>20)
	}
	b, err := os.ReadFile(path)
	if b == nil && err == nil {
		b = []byte{}
	}
	return b, err
}

// hashFile is "" for a file that is gone or can't be read.
func hashFile(path string) string {
	b, err := readRegular(path)
	if err != nil {
		return ""
	}
	return agent.BlobHash(b)
}

// factory makes LockedFiles checks.
func (l *fileLocks) factory(with core.RawJSON) (practice.Check, error) {
	if err := practice.DecodeWith(with, &struct{}{}); err != nil {
		return nil, err
	}
	return l.check, nil
}
