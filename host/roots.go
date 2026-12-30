package host

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// WithRoots adds workspace directories to the ones in Config.Roots. Surfaces
// confine ext/files and ext/exec to their roots, and they pass the same roots
// here. A server asking roots/list then sees the project the agent is working
// on.
func WithRoots(dirs ...string) AppOption {
	return func(o *appOptions) { o.roots = append(o.roots, dirs...) }
}

// WithAllowedRoots limits AddRoot, and so /add-dir, to these directories and
// the ones inside them. A server that takes commands over a network needs it.
// Otherwise anyone who can reach the server can add any directory on its
// machine to a session. Paths are compared after symlinks resolve. Without
// this option AddRoot accepts any directory, as a local terminal wants.
//
// The add_folder tool may also create a folder directly beside one of these.
//
// It doesn't limit Config.Roots, WithRoots or SetRoots, which the surface sets
// itself.
func WithAllowedRoots(dirs ...string) AppOption {
	return func(o *appOptions) {
		o.limitRoots = true
		o.allowedRoots = append(o.allowedRoots, dirs...)
	}
}

// rootSet is the host's answer to roots/list. The handler reads it on every
// request, so SetRoots changes what the next roots/list returns without
// reconnecting.
type rootSet struct {
	mu    sync.RWMutex
	roots []core.Root
	// limited and allowed are WithAllowedRoots, plus the folders add_folder
	// created. mu guards allowed.
	limited bool
	allowed []string
	// added are the folders added since the host started, in order. mu guards
	// it. A run keeps them in LabelFolders.
	added []string
	// change serializes AddRoot, so two /add-dir commands can't interleave
	// their extension calls.
	change sync.Mutex
}

func (r *rootSet) list(context.Context) ([]core.Root, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]core.Root{}, r.roots...), nil
}

func (r *rootSet) set(roots []core.Root) {
	r.mu.Lock()
	r.roots = roots
	r.mu.Unlock()
}

// resolve turns a path the model wrote into a file under one of the roots,
// for a server's file argument (SEP-2356). A relative path is taken from
// the first root. The path is checked after symlinks resolve, so a link
// inside a root can't reach a file outside it. Reading the roots on each
// call means a root added by SetRoots counts from the next call.
func (r *rootSet) resolve(p string) (string, error) {
	dirs := r.dirs()
	if len(dirs) == 0 {
		return "", errors.New("the host has no workspace roots")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dirs[0], p)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("no file %s", p)
	}
	if insideAny(dirs, real) {
		return real, nil
	}
	return "", fmt.Errorf("%s is outside the workspace roots (%s)", p, strings.Join(dirs, ", "))
}

// insideAny reports whether real, a path with its symlinks resolved, is one
// of dirs or under one.
func insideAny(dirs []string, real string) bool {
	for _, d := range dirs {
		rd, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		if rd, err = filepath.EvalSymlinks(rd); err != nil {
			continue
		}
		if rel, err := filepath.Rel(rd, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// permit applies WithAllowedRoots to dir, an absolute path that exists. It
// returns the path to add. Under a limit that is the resolved one, so
// replacing dir with a link later can't move the root.
func (r *rootSet) permit(dir string) (string, error) {
	if !r.limited {
		return dir, nil
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if allowed := r.allowedDirs(); !insideAny(allowed, real) {
		return "", fmt.Errorf("%s is outside the directories this server allows (%s)", dir, strings.Join(allowed, ", "))
	}
	return real, nil
}

func (r *rootSet) allowedDirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.allowed
}

// setAllowed replaces the list. The old slice is left alone, since it can be
// shared with other sessions' hosts.
func (r *rootSet) setAllowed(dirs []string) {
	r.mu.Lock()
	r.allowed = dirs
	r.mu.Unlock()
}

// dirs returns the file:// roots as local directories, in order.
func (r *rootSet) dirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var dirs []string
	for _, root := range r.roots {
		if u, err := url.Parse(root.URI); err == nil && u.Scheme == "file" {
			dirs = append(dirs, filepath.FromSlash(u.Path))
		}
	}
	return dirs
}

// resolveRoots turns directories into file:// roots: absolute, cleaned and
// deduplicated, each named by RootNames.
func resolveRoots(dirs []string) ([]core.Root, error) {
	var out []core.Root
	var paths []string
	seen := map[string]bool{}
	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, fmt.Errorf("host: root %q: %w", d, err)
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
		out = append(out, core.Root{URI: u.String()})
		paths = append(paths, abs)
	}
	for i, name := range RootNames(paths) {
		out[i].Name = name
	}
	return out, nil
}

// RootNames gives each directory a short name to show a person or a model. It
// is the last element of the path. Where two would match, each gets as many of
// its parents as tell them apart, so checkouts at chakra/main and mcpkit/main
// keep both parts. The names are in dirs' order, and dirs should be absolute
// and distinct.
func RootNames(dirs []string) []string {
	parts := make([][]string, len(dirs))
	depth := make([]int, len(dirs))
	names := make([]string, len(dirs))
	for i, d := range dirs {
		parts[i] = strings.Split(strings.Trim(filepath.ToSlash(filepath.Clean(d)), "/"), "/")
		depth[i] = 1
	}
	for {
		same := map[string][]int{}
		for i, p := range parts {
			names[i] = strings.Join(p[len(p)-depth[i]:], "/")
			same[names[i]] = append(same[names[i]], i)
		}
		grew := false
		for _, is := range same {
			for _, i := range is {
				if len(is) > 1 && depth[i] < len(parts[i]) {
					depth[i]++
					grew = true
				}
			}
		}
		if !grew {
			return names
		}
	}
}

// Roots returns the roots the host currently declares to MCP servers, as
// roots/list answers them. Nil when the host declares none.
func (a *App) Roots() []core.Root {
	if a.roots == nil {
		return nil
	}
	r, _ := a.roots.list(context.Background())
	return r
}

// SetRoots replaces the declared roots and sends
// notifications/roots/list_changed to every connected server, which then asks
// roots/list again. It needs the host to have started with at least one root.
// The roots capability is fixed at initialize. A host that advertised none
// cannot start declaring them mid-session, so SetRoots returns an error.
//
// A server that is not connected misses the notification, and reads the new
// list when it next asks. Every server on the stateless wire behaves the same
// way. That wire has no list_changed notification (SEP-2575), so its servers
// ask roots/list inside each tool call that needs it. The returned error
// joins the notify failures from the connected servers. The new roots are in
// place either way.
func (a *App) SetRoots(ctx context.Context, dirs ...string) error {
	if a.roots == nil {
		return errors.New("host: SetRoots needs the host to start with roots (Config.Roots or WithRoots)")
	}
	roots, err := resolveRoots(dirs)
	if err != nil {
		return err
	}
	a.roots.set(roots)
	var errs []error
	for _, m := range a.servers.group.Status() {
		c := a.clientByID(m.ID)
		if m.State != client.StateReady || c == nil || c.UsingStatelessWire() {
			continue
		}
		if err := c.NotifyRootsChanged(ctx); err != nil {
			errs = append(errs, fmt.Errorf("server %s: %w", m.ID, err))
		}
	}
	return errors.Join(errs...)
}

// AddRoot adds dir to the workspace for the rest of the session, as /add-dir
// does. Every extension that implements RootAdder widens its tools to dir,
// in registration order. Then the host declares the new root to MCP servers,
// as SetRoots does, and file inputs accept paths under it.
//
// A relative dir resolves against the first root rather than the process's
// working directory, so it means the same thing in agentchat and agentweb. A
// leading ~/ expands to the home directory. Adding a directory that is
// already a root does nothing and succeeds. WithAllowedRoots limits which
// directories it accepts.
//
// The change is all or nothing. If an extension refuses dir, the extensions
// before it get RemoveRoot, and the error names the one that refused. A
// server that misses the list_changed notification is logged rather than
// returned, since it reads the new list when it next asks. Like SetRoots,
// AddRoot needs the host to have started with at least one root.
func (a *App) AddRoot(ctx context.Context, dir string) error {
	if a.roots == nil {
		return errors.New("host: AddRoot needs the host to start with roots (Config.Roots or WithRoots)")
	}
	a.roots.change.Lock()
	defer a.roots.change.Unlock()
	return a.addRootLocked(ctx, dir)
}

// addRootLocked is AddRoot for a caller that holds roots.change.
func (a *App) addRootLocked(ctx context.Context, dir string) error {
	before := len(a.roots.addedDirs())
	if err := a.widenLocked(ctx, dir); err != nil {
		return err
	}
	if len(a.roots.addedDirs()) != before {
		a.persistFolders(ctx)
	}
	return nil
}

// widenLocked is addRootLocked without saving the folder to the run.
func (a *App) widenLocked(ctx context.Context, dir string) error {
	current := a.roots.dirs()
	abs, err := expandRoot(dir, current)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err != nil {
		return fmt.Errorf("host: add root %s: %w", dir, err)
	} else if !info.IsDir() {
		return fmt.Errorf("host: add root %s: not a directory", dir)
	}
	if slices.Contains(current, abs) {
		return nil
	}
	if abs, err = a.roots.permit(abs); err != nil {
		return fmt.Errorf("host: add root %s: %w", dir, err)
	}
	if slices.Contains(current, abs) {
		return nil
	}
	next := append(current, abs)
	if _, err := resolveRoots(next); err != nil {
		return err
	}

	var done []Extension
	for _, ext := range a.extensions {
		ra, ok := ext.(RootAdder)
		if !ok {
			continue
		}
		if err := ra.AddRoot(abs); err != nil {
			errs := []error{fmt.Errorf("host: extension %s refused %s: %w", ext.Name(), abs, err)}
			for i := len(done) - 1; i >= 0; i-- {
				if rerr := done[i].(RootAdder).RemoveRoot(abs); rerr != nil {
					errs = append(errs, fmt.Errorf("host: extension %s could not undo %s: %w", done[i].Name(), abs, rerr))
				}
			}
			return errors.Join(errs...)
		}
		done = append(done, ext)
	}

	if err := a.SetRoots(ctx, next...); err != nil && a.log != nil {
		a.log.Warn("host: some servers missed the roots change", "root", abs, "err", err)
	}
	a.roots.setAdded(append(slices.Clone(a.roots.addedDirs()), abs))
	return nil
}

// expandRoot makes dir absolute: ~/ against the home directory, and a
// relative path against the first root.
func expandRoot(dir string, roots []string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("host: add root: empty path")
	}
	if rest, ok := strings.CutPrefix(dir, "~/"); ok || dir == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("host: add root %s: %w", dir, err)
		}
		dir = filepath.Join(home, rest)
	} else if !filepath.IsAbs(dir) && len(roots) > 0 {
		dir = filepath.Join(roots[0], dir)
	}
	return filepath.Abs(dir)
}
