package agentsmd

import (
	"fmt"
	"path/filepath"
	"slices"
)

// addedRoot is a folder that joined the workspace after the system prompt was
// written. Its files go in the block shown before each model call, as a
// subdirectory's do, so the prompt stays the same.
type addedRoot struct {
	root string
	dirs []string // its startup chain, without the directories already read
	docs []doc    // the files as first read, for ChangesFreeze
}

func cleanRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("agentsmd: root %q: %w", dir, err)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return filepath.Clean(abs), nil
}

// AddRoot adds dir to the workspace mid-session, and the model sees its
// instruction files and rules from the next model call. Before the first turn
// they join the system prompt, like those of a root in Config.Roots. It
// implements host.RootAdder.
//
// A PrimaryOnly profile reads no startup files for dir, as it reads none for
// any root after the first. A subdirectory of dir still loads once a tool call
// names a path there. Adding a directory that is already a root does nothing
// and succeeds.
func (e *Extension) AddRoot(dir string) error {
	root, err := cleanRoot(dir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.unlock()
	if slices.Contains(e.l.roots, root) {
		return nil
	}
	e.l.roots = append(slices.Clip(e.l.roots), root)
	if !e.loaded || e.cfg.Profile.PrimaryOnly {
		return nil
	}
	a := addedRoot{root: root}
	for _, d := range e.l.chainFor(root) {
		if !slices.Contains(e.chainDirs, d) && !e.subdirs[d] && !e.inAdded(d) {
			a.dirs = append(a.dirs, d)
		}
	}
	a.docs = e.l.chain(a.dirs)
	e.added = append(e.added, a)
	for _, d := range a.docs {
		e.told[d.path] = d.text
	}
	if len(a.docs) > 0 {
		e.say("Instruction files found in %s: %s.", e.rel(root), e.rels(a.docs))
	}
	if e.cfg.Profile.Changes == ChangesFreeze {
		for _, r := range e.l.rules() {
			if r.root == root && !slices.ContainsFunc(e.startRules, func(o rule) bool { return o.path == r.path }) {
				e.startRules = append(slices.Clip(e.startRules), r)
			}
		}
	}
	return nil
}

// RemoveRoot undoes AddRoot, and the model stops seeing the folder's files.
// It implements host.RootAdder. It refuses a root from Config.Roots. A
// directory that isn't a root is not an error.
func (e *Extension) RemoveRoot(dir string) error {
	root, err := cleanRoot(dir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.unlock()
	i := slices.Index(e.l.roots, root)
	if i < 0 {
		return nil
	}
	if i < e.base {
		return fmt.Errorf("agentsmd: %s is a configured root and can't be removed", dir)
	}
	e.l.roots = slices.Delete(slices.Clone(e.l.roots), i, i+1)
	for _, a := range e.added {
		if a.root != root {
			continue
		}
		// The user asked for this, so it isn't announced as a deleted file.
		for _, d := range e.l.chain(a.dirs) {
			delete(e.told, d.path)
		}
	}
	e.added = slices.DeleteFunc(e.added, func(a addedRoot) bool { return a.root == root })
	e.startRules = slices.DeleteFunc(slices.Clone(e.startRules), func(r rule) bool { return r.root == root })
	for d := range e.subdirs {
		if e.l.inRoots(d) {
			continue
		}
		for _, s := range e.l.subdir(d) {
			delete(e.told, s.path)
		}
		delete(e.subdirs, d)
		delete(e.frozen, d)
		delete(e.nested, d)
	}
	if e.loaded {
		e.chainDirs = slices.DeleteFunc(slices.Clone(e.chainDirs), func(d string) bool {
			return !slices.Contains(e.l.chainDirs(), d)
		})
	}
	return nil
}

func (e *Extension) inAdded(dir string) bool {
	return slices.ContainsFunc(e.added, func(a addedRoot) bool { return slices.Contains(a.dirs, dir) })
}

// addedDocs returns the added folders' files as the model should see them now.
// Called with mu held.
func (e *Extension) addedDocs() []doc {
	var out []doc
	for _, a := range e.added {
		docs := a.docs
		if e.cfg.Profile.Changes == ChangesNotice {
			docs = e.l.chain(a.dirs)
		}
		for _, d := range docs {
			d.label = joinLabel(d.label, "applies within "+a.root)
			out = append(out, d)
		}
	}
	return out
}
