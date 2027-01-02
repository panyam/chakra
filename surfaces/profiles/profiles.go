// Package profiles is the --profile flag of agentchat and agentweb: a folder
// with an agent's config, and a folder with its sessions. It also finds the
// one server that runs a profile, so agentchat can attach to it.
package profiles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FolderEnv names the environment variable that says where a profile's
// sessions go, in place of ~/.chakra/profiles/<name>. It wins over --profile.
const FolderEnv = "CHAKRA_PROFILE_FOLDER"

// The files a profile's folder holds.
const (
	configFile    = "config.json"
	workspaceFile = "workspace.json"
)

// Profile is an agent's setup and the place for its sessions.
type Profile struct {
	// Name is the last part of what --profile said.
	Name string
	// Dir holds config.json and, optionally, workspace.json. It is absolute,
	// with symlinks resolved, so two spellings of one folder compare equal.
	Dir string
	// State holds the sessions, the checkpoints and the running server's
	// record. For a profile given by name it is the same folder as Dir.
	State string

	// spec is what --profile said, for messages.
	spec string
	// old says that State is still in ~/.agentchat, and newState is where it
	// belongs.
	old      bool
	newState string
}

// Open finds the profile that spec names. A spec with a slash, or "." or "..",
// is a path to the folder with the config, and anything else is a name under
// ~/.chakra/profiles. It returns nil when spec is empty and FolderEnv is unset.
// A profile that is only in ~/.agentchat, where they all used to be, is used
// from there.
//
// A profile that spec names must have a config.json, so a typo is an error.
// FolderEnv alone may point at an empty or missing folder, since it then only
// says where sessions go.
func Open(spec string) (*Profile, error) {
	folder := os.Getenv(FolderEnv)
	if spec == "" && folder == "" {
		return nil, nil
	}
	p := &Profile{Name: spec, spec: spec}
	isPath := spec == "." || spec == ".." || strings.ContainsRune(filepath.ToSlash(spec), '/')
	if isPath {
		dir, err := filepath.Abs(spec)
		if err != nil {
			return nil, err
		}
		p.Dir, p.Name = dir, filepath.Base(dir)
		if p.Name == string(filepath.Separator) {
			return nil, fmt.Errorf("--profile %s has no name: it is the root folder", spec)
		}
	}
	if folder != "" {
		abs, err := filepath.Abs(folder)
		if err != nil {
			return nil, err
		}
		p.State = abs
		if p.Name == "" {
			p.Name = filepath.Base(abs)
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		p.newState = filepath.Join(home, homeDir, profilesDir, p.Name)
		p.State, p.old = pick(p.newState, filepath.Join(home, oldHomeDir, p.Name))
	}
	if !isPath {
		p.Dir = p.State
	}
	if spec != "" {
		if _, err := os.Stat(filepath.Join(p.Dir, configFile)); err != nil {
			return nil, fmt.Errorf("no profile %q: %w", spec, err)
		}
	}
	if err := os.MkdirAll(p.State, 0o700); err != nil {
		return nil, err
	}
	var err error
	if p.Dir, err = filepath.EvalSymlinks(p.Dir); err != nil {
		return nil, err
	}
	p.State, err = filepath.EvalSymlinks(p.State)
	return p, err
}

// Flags are the profile's values for the flags that agentchat and agentweb
// share, by flag name. A flag that the user passed wins over them.
func (p *Profile) Flags() (map[string]string, error) {
	out := map[string]string{
		"session-store":    "sqlite://" + filepath.Join(p.State, "sessions.db"),
		"checkpoint-store": filepath.Join(p.State, "checkpoints"),
	}
	for flag, name := range map[string]string{"config": configFile, "workspace-config": workspaceFile} {
		path := filepath.Join(p.Dir, name)
		switch _, err := os.Stat(path); {
		case err == nil:
			out[flag] = path
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
	}
	return out, nil
}

// Arg is the --profile flag that opens this profile again, for a message that
// says which command to run. It is empty when only FolderEnv chose it.
func (p *Profile) Arg() string {
	if p.spec == "" {
		return ""
	}
	return " --profile " + p.spec
}
