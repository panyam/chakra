package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	agentsurfaces "github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/coding"
	web "github.com/panyam/chakra/surfaces/web"
)

// codingOptions are the --coding flags. With dir set, agentweb serves the
// coding agent at /code/ beside chat (#178).
type codingOptions struct {
	// dir holds the coding agent's config.json and workspace.json.
	dir string
	// workspace lists the folders a coding session can work in, and each
	// session picks one or more of them. fixture is copied into a fresh
	// repository for each session instead. Exactly one is set.
	workspace []string
	fixture   string
	// active and model pick the config's connection and its model.
	active string
	model  string
	// demo runs every coding session on codingDemoProvider instead of a
	// connection from the config, so /code/ needs no key.
	demo bool
	// instructions overrides the workspace file's agentsmd preset.
	instructions string
	// stateDir holds a folder per session. Empty uses the system temp dir.
	stateDir string
	// store is the server's session store, so coding sessions persist like
	// chat ones. Nil keeps them in memory.
	store agent.RunStore
	// sessions lets a coding session message the server's other sessions.
	sessions *web.SessionManager
	// spec is what coding sessions share with chat ones: the tool-result
	// store, memory, compaction and telemetry.
	spec agentsurfaces.AppSpec
}

// provider returns the scripted model under --coding-demo, and nil, which
// builds the config's connection, otherwise.
func (o codingOptions) provider() agent.Provider {
	if o.demo {
		return codingDemoProvider{}
	}
	return nil
}

// codingProduct checks the --coding flags and returns the product agentweb
// registers. Each session gets its own folder outside the workspace, named by
// its session id, with its checkpoints and, under --coding-fixture, its copy
// of the fixture. The agent can't read or edit its own snapshots there. With
// a session store the folder outlives a restart, so the session resumes on
// the same files. Without one, closing the session removes the folder.
func codingProduct(o codingOptions) (web.Product, error) {
	for _, f := range []string{coding.ConfigFile, coding.WorkspaceFile} {
		if _, err := os.Stat(filepath.Join(o.dir, f)); err != nil {
			return web.Product{}, fmt.Errorf("--coding %s: %w", o.dir, err)
		}
	}
	switch {
	case len(o.workspace) == 0 && o.fixture == "":
		return web.Product{}, errors.New("--coding needs --coding-workspace (a folder to work in) or --coding-fixture (copied fresh for each session)")
	case len(o.workspace) > 0 && o.fixture != "":
		return web.Product{}, errors.New("--coding-workspace and --coding-fixture can't both be set")
	}
	if err := checkInstructions(o.instructions); err != nil {
		return web.Product{}, err
	}
	folders, err := workspaceFolders("--coding-workspace", o.workspace)
	if err != nil {
		return web.Product{}, err
	}
	base := o.stateDir
	if base == "" {
		base = filepath.Join(os.TempDir(), "agentweb-coding")
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return web.Product{}, err
	}
	// The file tools compare resolved paths, and macOS temp dirs sit behind
	// a /var -> /private/var symlink.
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return web.Product{}, err
	}
	build := func(ctx context.Context, session web.SessionSpec) (*host.App, error) {
		id := session.ID
		dir := filepath.Join(base, id)
		_, err := os.Stat(dir)
		resuming := err == nil
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		// A source's id is its folder, and the server checked that the folder
		// is still on the list.
		roots, allowed := session.Sources, folders
		if o.fixture != "" {
			root := filepath.Join(dir, "repo")
			roots, allowed = []string{root}, []string{root}
			if resuming {
				if _, err := os.Stat(root); err != nil {
					return nil, fmt.Errorf("session %s: its copy of the fixture is gone: %w", id, err)
				}
			} else if err := coding.CopyFixture(o.fixture, root); err != nil {
				return nil, err
			}
		}
		spec := o.spec
		spec.Options = append(slices.Clone(spec.Options), host.WithAllowedRoots(allowed...))
		if o.sessions != nil {
			spec.Options = append(spec.Options, host.WithExtension(o.sessions.Messaging(id)))
		}
		spec.Workspace.Roots = roots[1:]
		return coding.Spec{
			Dir:             o.dir,
			Root:            roots[0],
			Preset:          session.Preset,
			Provider:        o.provider(),
			Active:          o.active,
			Model:           o.model,
			Instructions:    o.instructions,
			CheckpointStore: filepath.Join(dir, "checkpoints"),
			RunStore:        o.store,
			App:             spec,
		}.Build(ctx)
	}
	remove := func(id string) { os.RemoveAll(filepath.Join(base, id)) }
	var sources func(context.Context) []web.Source
	if len(folders) > 0 {
		sources = func(ctx context.Context) []web.Source { return folderSources(ctx, folders) }
	}
	return web.Product{
		Sources: sources,
		Name:    "coding", Path: "/code/",
		Title: "Coding agent", Description: "Edits a repository, runs its commands and asks before the risky ones",
		Build: build, Close: remove,
	}, nil
}

// workspaceFolders makes the folders of a repeated flag absolute, and drops
// repeats. One that is missing fails here, before a session needs it.
func workspaceFolders(flag string, dirs []string) ([]string, error) {
	var out []string
	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(abs); err != nil {
			return nil, fmt.Errorf("%s %s: %w", flag, d, err)
		} else if !info.IsDir() {
			return nil, fmt.Errorf("%s %s: not a directory", flag, d)
		}
		if !slices.Contains(out, abs) {
			out = append(out, abs)
		}
	}
	return out, nil
}

// folderSources describes the folders for the "new session" picker. A
// folder's id is its path, which stays the same when the list changes and its
// short name doesn't.
func folderSources(ctx context.Context, folders []string) []web.Source {
	out := make([]web.Source, len(folders))
	for i, name := range host.RootNames(folders) {
		out[i] = web.Source{ID: folders[i], Name: name, Detail: folders[i], Branch: gitBranch(ctx, folders[i])}
	}
	return out
}

// chatSources is the --workspace folders, which every chat session has.
func chatSources(folders []string) []web.Source {
	out := make([]web.Source, len(folders))
	for i, name := range host.RootNames(folders) {
		out[i] = web.Source{ID: folders[i], Name: name}
	}
	return out
}

// gitBranch is the branch dir is on, or "" outside git and on a detached HEAD.
func gitBranch(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "branch", "--show-current").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
