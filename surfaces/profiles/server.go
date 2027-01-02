package profiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Server is a profile's running server.
type Server struct {
	PID int `json:"pid"`
	// URL is where this machine reaches it. It is empty until the server
	// listens.
	URL string `json:"url"`
	// Dir is the Dir of the profile it was started with. Two folders with the
	// same name share one State, and so one server.
	Dir string `json:"dir"`
	// Workspace is the server's --workspace folders, absolute.
	Workspace []string `json:"workspace"`
}

// The files in State. A server holds the lock on serverLock while it lives,
// and the system frees it when the server dies, however that happens. So the
// lock says whether a server runs, and serverRecord only describes it.
//
// Whoever tests or takes serverLock, or touches the other two, holds
// stateLock for that moment. Without it, a test could take the lock from a
// server that is starting, or read the record of the server before it.
const (
	serverRecord = "server.json"
	serverLock   = "server.lock"
	stateLock    = "state.lock"
	startLock    = "start.lock"
	lastFolder   = "folder"
)

// Running returns the profile's server, or nil when none runs.
func (p *Profile) Running() (*Server, error) {
	unlock, err := p.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return p.running()
}

func (p *Profile) running() (*Server, error) {
	f, err := lock(p.file(serverLock), false)
	if err == nil {
		return nil, f.Close()
	}
	if !errors.Is(err, errLocked) {
		return nil, err
	}
	b, err := os.ReadFile(p.file(serverRecord))
	if err != nil {
		return nil, err
	}
	s := &Server{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w", p.file(serverRecord), err)
	}
	return s, nil
}

// Use records that p.Dir is using the sessions in State. It returns a note
// for the user when another folder with the same name used them last, or when
// State is still in ~/.agentchat. It is an error while a server for that other
// folder runs, since the two would write the same sessions under different
// configs.
func (p *Profile) Use() (note string, err error) {
	unlock, err := p.lockState()
	if err != nil {
		return "", err
	}
	defer unlock()
	return p.use()
}

func (p *Profile) use() (string, error) {
	s, err := p.running()
	if err != nil {
		return "", err
	}
	if s != nil && s.Dir != p.Dir {
		return "", fmt.Errorf("the server for %s has the sessions in %s. Stop it with \"agentchat down%s\", or set %s to keep this one's elsewhere",
			s.Dir, p.State, p.Arg(), FolderEnv)
	}
	b, err := os.ReadFile(p.file(lastFolder))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	last := strings.TrimSpace(string(b))
	if last == p.Dir {
		return p.moveNote(), nil
	}
	if err := os.WriteFile(p.file(lastFolder), []byte(p.Dir+"\n"), 0o600); err != nil {
		return "", err
	}
	// A profile given by name that moved isn't another folder.
	if _, err := os.Stat(last); last == "" || errors.Is(err, fs.ErrNotExist) && p.Dir == p.State {
		return p.moveNote(), nil
	}
	note := fmt.Sprintf("the sessions in %s were last used from %s. Both folders are called %s, so they share them", p.State, last, p.Name)
	if move := p.moveNote(); move != "" {
		note += ".\nnote: " + move
	}
	return note, nil
}

// moveNote tells the user how to move a profile out of ~/.agentchat, or is
// empty when it isn't there.
func (p *Profile) moveNote() string {
	if !p.old {
		return ""
	}
	return fmt.Sprintf("profiles are in ~/.chakra/profiles now, and this one is still in %s. To move it, run \"agentchat down%s\", then: mkdir -p %q && mv %q %q",
		p.State, p.Arg(), filepath.Dir(p.newState), p.State, p.newState)
}

// held keeps each open claim reachable. An os.File closes itself when it is
// garbage collected, and that would free the lock of a live server.
var held sync.Map

// Claim is held by the process that serves a profile.
type Claim struct {
	p      *Profile
	server Server
	lock   *os.File
	// Note is what Use returned.
	Note string
}

// Serve makes this process the profile's server, with its --workspace
// folders. It is an error when another one runs. Close ends the claim, and so
// does the end of the process.
func (p *Profile) Serve(workspace []string) (*Claim, error) {
	unlock, err := p.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()
	note, err := p.use()
	if err != nil {
		return nil, err
	}
	s, err := p.running()
	if err != nil {
		return nil, err
	}
	if s != nil {
		at := ""
		if s.URL != "" {
			at = " at " + s.URL
		}
		return nil, fmt.Errorf("a server for %s is already running%s. Stop it with \"agentchat down%s\"", p.Name, at, p.Arg())
	}
	workspace, err = Folders(workspace)
	if err != nil {
		return nil, err
	}
	f, err := lock(p.file(serverLock), false)
	if err != nil {
		return nil, err
	}
	c := &Claim{p: p, lock: f, Note: note, server: Server{PID: os.Getpid(), Dir: p.Dir, Workspace: workspace}}
	if err := c.write(); err != nil {
		f.Close()
		return nil, err
	}
	held.Store(c, nil)
	return c, nil
}

// Listening records where the server answers.
func (c *Claim) Listening(url string) error {
	unlock, err := c.p.lockState()
	if err != nil {
		return err
	}
	defer unlock()
	c.server.URL = url
	return c.write()
}

func (c *Claim) write() error {
	b, err := json.MarshalIndent(c.server, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.p.file(serverRecord), b, 0o600)
}

// Close lets another server take the profile.
func (c *Claim) Close() error {
	held.Delete(c)
	return c.lock.Close()
}

// LockStart waits until no other process is starting the profile's server in
// the background, and holds off the next one until unlock. So two terminals
// opened at once start one server.
func (p *Profile) LockStart() (unlock func(), err error) { return p.wait(startLock) }

func (p *Profile) lockState() (unlock func(), err error) { return p.wait(stateLock) }

func (p *Profile) wait(name string) (func(), error) {
	f, err := lock(p.file(name), true)
	if err != nil {
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (p *Profile) file(name string) string { return filepath.Join(p.State, name) }

// Folders makes each path absolute and resolves its symlinks, so two
// spellings of one folder compare equal.
func Folders(paths []string) ([]string, error) {
	var out []string
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if abs, err = filepath.EvalSymlinks(abs); err != nil {
			return nil, err
		}
		out = append(out, abs)
	}
	return out, nil
}
