package lsp

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// within reports whether path, absolute and clean, is root or under it.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// AddRoot widens the servers to dir mid-session. Each running server gets
// dir as one more workspace folder, so a write there is checked and the
// navigation tools accept paths under it. The repository map is built again in
// the background, and the old one is shown until the new one is ready. It
// implements host.RootAdder.
//
// Adding a directory that is already a root does nothing and succeeds. A
// server that has died doesn't fail the call, since the other tools can still
// use the folder. A write there then reports that the server didn't answer.
func (e *Extension) AddRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("lsp: resolve root %s: %w", dir, err)
	}
	if !e.pool.addRoot(abs) {
		return nil
	}
	for _, c := range e.pool.clients {
		c.changeFolders([]string{abs}, nil)
	}
	e.rebuildMap()
	return nil
}

// RemoveRoot undoes AddRoot. Each server drops the folder, and the extension
// forgets the problems it held for files there. It implements host.RootAdder.
// It refuses a root from Config.Roots. A directory that isn't a root is not an
// error.
func (e *Extension) RemoveRoot(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("lsp: resolve root %s: %w", dir, err)
	}
	removed, err := e.pool.removeRoot(abs)
	if err != nil || !removed {
		return err
	}
	for _, c := range e.pool.clients {
		c.changeFolders(nil, []string{abs})
	}
	e.mu.Lock()
	for path := range e.touched {
		if !e.pool.covers(path) {
			delete(e.touched, path)
		}
	}
	e.mu.Unlock()
	e.rebuildMap()
	return nil
}

func (e *Extension) rebuildMap() {
	if e.repoMap != nil {
		e.repoMap.build(e.pool)
	}
}

// rootList returns the current roots. Callers must not modify the slice.
func (p *pool) rootList() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.roots
}

// covers reports whether path is inside a workspace root.
func (p *pool) covers(path string) bool {
	return slices.ContainsFunc(p.rootList(), func(r string) bool { return within(r, path) })
}

func (p *pool) addRoot(abs string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Contains(p.roots, abs) {
		return false
	}
	p.roots = append(slices.Clip(p.roots), abs)
	return true
}

func (p *pool) removeRoot(abs string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.Index(p.roots, abs)
	if i < 0 {
		return false, nil
	}
	if i < p.base {
		return false, fmt.Errorf("lsp: %s is a configured root and can't be removed", abs)
	}
	p.roots = slices.Delete(slices.Clone(p.roots), i, i+1)
	return true, nil
}

// covers reports whether path is inside one of the client's roots.
func (c *client) covers(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.coversLocked(path)
}

func (c *client) coversLocked(path string) bool {
	return slices.ContainsFunc(c.roots, func(r string) bool { return within(r, path) })
}

// changeFolders tells the server which workspace folders came and went. The
// client's own list changes first, because it drops diagnostics for a file
// outside its roots, and the server can publish before notify returns.
func (c *client) changeFolders(added, removed []string) {
	c.mu.Lock()
	roots := slices.DeleteFunc(slices.Clone(c.roots), func(r string) bool { return slices.Contains(removed, r) })
	c.roots = append(roots, added...)
	var left []string
	for path := range c.open {
		if !c.coversLocked(path) {
			left = append(left, path)
		}
	}
	for path := range c.diags {
		if !c.coversLocked(path) {
			delete(c.diags, path)
		}
	}
	c.mu.Unlock()
	for _, path := range left {
		c.closeDocument(path)
	}
	// A failed write means the server is gone, and AddRoot allows for that.
	_ = c.conn.notify("workspace/didChangeWorkspaceFolders", map[string]any{
		"event": map[string]any{"added": folders(added), "removed": folders(removed)},
	})
}

// folders is roots as the protocol's WorkspaceFolder list.
func folders(roots []string) []map[string]any {
	out := make([]map[string]any, 0, len(roots))
	for _, r := range roots {
		out = append(out, map[string]any{"uri": pathToURI(r), "name": filepath.Base(r)})
	}
	return out
}
