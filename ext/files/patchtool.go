package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// PatchTool is the multi-file patch tool's name.
const PatchTool = "apply_patch"

func patchDef() core.ToolDef {
	return core.ToolDef{
		Name:  PatchTool,
		Title: "Apply a patch",
		Description: "Change one or more files in one call: add, delete, update and rename. Pass the whole patch as input:\n\n" +
			"*** Begin Patch\n*** Update File: path/to/file.go\n@@ func Example\n context line\n-removed line\n+added line\n" +
			"*** Add File: path/to/new.go\n+every line of the new file\n*** Delete File: path/to/old.go\n*** End Patch\n\n" +
			"An update may add \"*** Move to: new/path\" after its header to rename the file. Give a few unchanged lines of context around each change, " +
			"so the hunk is found by its content; \"@@ text\" first finds a line such as a function header to search after. " +
			"The patch applies completely or not at all: if one hunk doesn't match, no file changes and the error names the hunk.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"input"},
			"properties": map[string]any{
				"input": map[string]any{"type": "string", "description": "The patch, from *** Begin Patch to *** End Patch."},
			},
		},
		// Absent destructiveHint reads as destructive, as for the other writes;
		// surfaces marks it reversible where a checkpoint covers it.
	}
}

// patchOp is one file change, worked out in full before anything is written.
type patchOp struct {
	fp filePatch

	wr   *workspaceRoot
	rel  string
	mode os.FileMode
	// had and old are the file's state before the patch, for rollback.
	had bool
	old string
	// nw is what the file (or its move target) becomes.
	nw string

	// to and toRel are an update's move target.
	to    *workspaceRoot
	toRel string
}

// applyPatch runs apply_patch. It works out every file's new content first,
// so a hunk that doesn't match, a path outside the roots, or a file in the
// wrong state stops the call before anything is written. Then it writes each
// file atomically, and if a write fails part-way it puts back the files it
// already changed.
func (s *Source) applyPatch(args map[string]any) *core.ToolResult {
	text, ok := args["input"].(string)
	if !ok || strings.TrimSpace(text) == "" {
		return toolError("apply_patch needs input: the patch, from *** Begin Patch to *** End Patch")
	}
	patches, err := parsePatch(text)
	if err != nil {
		return toolError("apply_patch: " + err.Error())
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	ops, err := s.planPatch(patches)
	if err != nil {
		return toolError("apply_patch: " + err.Error() + ". No file was changed." + s.untoldIn(patches))
	}
	if err := s.commitPatch(ops); err != nil {
		return toolError("apply_patch: " + err.Error())
	}
	changed := s.seePatch(ops)

	var b strings.Builder
	b.WriteString("Patch applied:\n")
	var files []map[string]any
	for i, op := range ops {
		path, verb := op.wr.abs(op.rel), ""
		entry := map[string]any{}
		switch {
		case op.fp.Kind == kindAdd:
			verb = "A"
		case op.fp.Kind == kindDelete:
			verb = "D"
		case op.to != nil:
			verb = "R"
			entry["from"] = path
			path = op.to.abs(op.toRel)
		default:
			verb = "M"
		}
		entry["path"], entry["change"] = path, verb
		if op.fp.Kind != kindDelete {
			entry["hash"] = Hash(op.nw)
			fmt.Fprintf(&b, "%s %s (hash: %s)%s\n", verb, path, Hash(op.nw), changed[i])
		} else {
			fmt.Fprintf(&b, "%s %s\n", verb, path)
		}
		files = append(files, entry)
	}
	return &core.ToolResult{
		Content:           []core.Content{{Type: "text", Text: strings.TrimRight(b.String(), "\n")}},
		StructuredContent: map[string]any{"files": files},
	}
}

// seePatch records what a patch left in each file. It returns, for each op, the
// changes by others that the agent hasn't been told of. A patch has no hash to
// say which version it was written for, and its answer gives a new one.
func (s *Source) seePatch(ops []patchOp) []string {
	changed := make([]string, len(ops))
	for i, op := range ops {
		from := op.wr.abs(op.rel)
		if op.fp.Kind == kindDelete {
			s.seen.remove(from)
			continue
		}
		s.seen.add(from, op.nw, byAgent)
		changed[i] = changeReport(s.seen.untold(from))
		to := from
		if op.to != nil {
			s.seen.remove(from)
			to = op.to.abs(op.toRel)
			s.seen.add(to, op.nw, byAgent)
		}
		s.seen.tell(to, Hash(op.nw))
	}
	return changed
}

// untoldIn lists the changes the agent hasn't been told of in the files a
// refused patch names, since one of them may be why it was refused.
func (s *Source) untoldIn(patches []filePatch) string {
	var b strings.Builder
	for _, fp := range patches {
		wr, rel, err := s.resolveWrite(fp.Path)
		if err != nil {
			continue
		}
		if changed := changeReport(s.seen.untold(wr.abs(rel))); changed != "" {
			fmt.Fprintf(&b, "\n%s%s", fp.Path, changed)
			s.seen.tell(wr.abs(rel), s.seen.newest(wr.abs(rel)))
		}
	}
	return b.String()
}

func (s *Source) planPatch(patches []filePatch) ([]patchOp, error) {
	ops := make([]patchOp, 0, len(patches))
	for _, fp := range patches {
		wr, rel, err := s.resolveWrite(fp.Path)
		if err != nil {
			return nil, err
		}
		op := patchOp{fp: fp, wr: wr, rel: rel, mode: 0o644}
		info, statErr := wr.h.Stat(rel)
		switch {
		case statErr == nil && !info.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", fp.Path)
		case statErr == nil:
			b, err := wr.h.ReadFile(rel)
			if err != nil {
				return nil, errors.New(escapeMessage(fp.Path, err))
			}
			op.had, op.old, op.mode = true, string(b), info.Mode().Perm()
			s.seen.add(wr.abs(rel), op.old, s.seen.runningNow())
		case !errors.Is(statErr, os.ErrNotExist):
			return nil, errors.New(escapeMessage(fp.Path, statErr))
		}

		switch fp.Kind {
		case kindAdd:
			if op.had {
				return nil, fmt.Errorf("can't add %s: it already exists; use *** Update File to change it", fp.Path)
			}
			op.nw = fp.Content
		case kindDelete:
			if !op.had {
				return nil, fmt.Errorf("can't delete %s: it doesn't exist", fp.Path)
			}
			// A delete has no context lines to match, so nothing else would
			// notice a change the agent hasn't seen.
			if changeReport(s.seen.untold(wr.abs(rel))) != "" {
				return nil, fmt.Errorf("can't delete %s: it changed since you read it", fp.Path)
			}
		case kindUpdate:
			if !op.had {
				return nil, fmt.Errorf("can't update %s: it doesn't exist; use *** Add File to create it", fp.Path)
			}
			op.nw = op.old
			if len(fp.Chunks) > 0 {
				nw, err := applyChunks(op.old, fp.Chunks)
				if err != nil {
					return nil, fmt.Errorf("%s: %v", fp.Path, err)
				}
				op.nw = nw
			}
			if fp.MoveTo != "" {
				to, toRel, err := s.resolveWrite(fp.MoveTo)
				if err != nil {
					return nil, err
				}
				if _, err := to.h.Stat(toRel); err == nil {
					return nil, fmt.Errorf("can't move %s to %s: the target exists", fp.Path, fp.MoveTo)
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, errors.New(escapeMessage(fp.MoveTo, err))
				}
				op.to, op.toRel = to, toRel
			}
		}
		ops = append(ops, op)
	}
	return ops, nil
}

// commitPatch writes the planned changes in order. On a failure it undoes the
// ones already made, newest first. If the undo fails too, it reports both
// errors, since the caller then has to know what state the workspace is in.
func (s *Source) commitPatch(ops []patchOp) error {
	var undo []func() error
	fail := func(err error) error {
		var bad []string
		for i := len(undo) - 1; i >= 0; i-- {
			if uerr := undo[i](); uerr != nil {
				bad = append(bad, uerr.Error())
			}
		}
		if len(bad) > 0 {
			return fmt.Errorf("%v, and putting back the files already changed failed too: %s", err, strings.Join(bad, "; "))
		}
		return fmt.Errorf("%v. The files already changed were put back", err)
	}
	restore := func(wr *workspaceRoot, rel, content string, mode os.FileMode) func() error {
		return func() error { return s.writeThroughRoot(wr, rel, content, mode) }
	}
	remove := func(wr *workspaceRoot, rel string) func() error {
		return func() error { return wr.h.Remove(rel) }
	}
	for _, op := range ops {
		switch {
		case op.fp.Kind == kindDelete:
			if err := op.wr.h.Remove(op.rel); err != nil {
				return fail(fmt.Errorf("can't delete %s: %v", op.fp.Path, err))
			}
			undo = append(undo, restore(op.wr, op.rel, op.old, op.mode))

		case op.to != nil:
			if err := s.mkdirFor(op.to, op.toRel); err != nil {
				return fail(fmt.Errorf("can't move %s to %s: %v", op.fp.Path, op.fp.MoveTo, err))
			}
			if err := s.writeThroughRoot(op.to, op.toRel, op.nw, op.mode); err != nil {
				return fail(fmt.Errorf("can't write %s: %v", op.fp.MoveTo, err))
			}
			undo = append(undo, remove(op.to, op.toRel))
			if err := op.wr.h.Remove(op.rel); err != nil {
				return fail(fmt.Errorf("can't remove %s after moving it: %v", op.fp.Path, err))
			}
			undo = append(undo, restore(op.wr, op.rel, op.old, op.mode))

		default:
			if !op.had {
				if err := s.mkdirFor(op.wr, op.rel); err != nil {
					return fail(fmt.Errorf("can't create %s: %v", op.fp.Path, err))
				}
			}
			write := s.writeThroughRoot
			if op.had {
				write = func(wr *workspaceRoot, rel, content string, mode os.FileMode) error {
					return s.replaceFile(wr, rel, op.old, content, mode)
				}
			}
			if err := write(op.wr, op.rel, op.nw, op.mode); err != nil {
				return fail(fmt.Errorf("can't write %s: %v", op.fp.Path, err))
			}
			if op.had {
				undo = append(undo, restore(op.wr, op.rel, op.old, op.mode))
			} else {
				undo = append(undo, remove(op.wr, op.rel))
			}
		}
	}
	return nil
}

// mkdirFor creates rel's directory through the root, so it can't climb out.
func (s *Source) mkdirFor(wr *workspaceRoot, rel string) error {
	if dir := filepath.Dir(rel); dir != "." {
		return wr.h.MkdirAll(dir, 0o755)
	}
	return nil
}

// patchPaths lists every file a patch call would touch, both ends of a move
// included, as absolute paths. A patch that doesn't parse, or names a path
// outside the roots, touches nothing.
func (s *Source) patchPaths(args map[string]any) []string {
	text, _ := args["input"].(string)
	patches, err := parsePatch(text)
	if err != nil {
		return nil
	}
	var out []string
	for _, fp := range patches {
		for _, p := range []string{fp.Path, fp.MoveTo} {
			if p == "" {
				continue
			}
			wr, rel, err := s.resolve(p)
			if err != nil {
				return nil
			}
			out = append(out, wr.abs(rel))
		}
	}
	return out
}
