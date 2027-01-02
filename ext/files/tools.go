package files

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Config configures the tool source.
type Config struct {
	// Roots confine every path these tools will touch. At least one is
	// required, and the first is primary: a relative path resolves against it.
	//
	// Roots is a set, not a single directory, because a session rarely works
	// in only one repository. The ordinary task spans repositories. An agent
	// confined to one of them edits an API and reports success, while the
	// caller it broke is in another (issue 1314).
	//
	// There is no "unset means anywhere" mode on purpose. A model drives these
	// tools, and its instructions can come from content it read instead of
	// from the user. After the fact, nobody can tell the two apart (see
	// agent.Spotlight). An unconfined editor turns any such instruction into a
	// write to an arbitrary path.
	//
	// Naming a common parent instead of listing the roots is not a shortcut.
	// It silently widens confinement to everything else under that parent,
	// and Roots exists to prevent exactly that.
	Roots []string

	// Exclude names directories that list_files and search_files skip, by
	// base name or by a path.Match pattern. Nil means DefaultExclude; an
	// explicitly empty non-nil slice means exclude nothing.
	//
	// This is not .gitignore and deliberately does not read one. See
	// DefaultExclude for why the two questions are different.
	Exclude []string

	// EditTools picks which editing tools are offered: "edit_file" (anchored
	// replacements checked against the hash read_file returned), "apply_patch"
	// (a multi-file patch in the *** Begin Patch envelope), or both. Nil means
	// both. Models trained on one format do measurably worse when made to use
	// the other, so a profile offers the format that its model writes.
	//
	// "edit_ranges" (EditRanges) in place of "edit_file" offers edit_file with
	// from/to, after and before too. On the coding exercise, gpt-5.5 repeated
	// 64% less text per change with it. deepseek-chat hardly uses the keys,
	// and gains nothing from them (#609, #769).
	//
	// A connection's own editTools wins over this one, for the calls that
	// connection answers (#769). See Extension.SetConnections.
	EditTools []string

	// ReadOnly offers only read_file, list_files and search_files. It wins
	// over EditTools, a connection's included, and a call to any other tool
	// is refused.
	ReadOnly bool
}

// Source serves the workspace tools over agent.ToolSource. They are
// read_file, write_file, delete_file, list_files and search_files, plus
// edit_file, apply_patch or both, as Config.EditTools chooses.
//
// The pairing is deliberate. edit_file's staleness check needs a hash, and the
// caller can only get that hash by reading. A read tool that did not return
// one would make the precondition unusable, and the whole mechanism would be
// decoration.
type Source struct {
	// mu guards roots. AddRoot and RemoveRoot replace the slice rather than
	// change it in place, so a reader keeps a consistent list after rootList
	// returns.
	mu    sync.RWMutex
	roots []*workspaceRoot
	// base counts the roots the source was built with. RemoveRoot never
	// removes those.
	base    int
	exclude []string
	defs    []core.ToolDef
	// editTools is Config.EditTools, and byConnection holds the connections that
	// set their own (#769). Both are fixed before the first tool listing.
	editTools    []string
	byConnection map[string][]string
	// seen holds the texts the agent was given, by file and hash.
	seen *seenTexts
	// readOnly is Config.ReadOnly.
	readOnly bool

	// writing is held while a tool compares a file with what the agent saw and
	// then writes it. Two edits in one reply run in parallel, and each has to
	// see the other's.
	writing sync.Mutex
}

// workspaceRoot is one confined directory: the handle that enforces it and the
// absolute path used to render results back to the model.
type workspaceRoot struct {
	path string
	h    *os.Root
}

// NewSource builds the source, opening each of Config.Roots as a confined
// directory handle.
//
// The handle is the confinement. Checking a path and then opening it by name
// are two operations. Every escape that this package cares about happens in
// the gap between them. A symlink is followed at open time, not at check time,
// and the filesystem can change in between. os.Root resolves each component at
// open time against the directory it holds, so the check and the use are the
// same act.
func NewSource(cfg Config) (*Source, error) {
	if len(cfg.Roots) == 0 {
		return nil, fmt.Errorf("files: Config.Roots needs at least one directory")
	}
	var roots []*workspaceRoot
	for _, r := range cfg.Roots {
		if r == "" {
			return nil, fmt.Errorf("files: Config.Roots contains an empty path")
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, fmt.Errorf("files: resolve root %s: %w", r, err)
		}
		h, err := os.OpenRoot(abs)
		if err != nil {
			return nil, fmt.Errorf("files: open root %s: %w", r, err)
		}
		roots = append(roots, &workspaceRoot{path: abs, h: h})
	}
	// Nil means "the caller did not choose", empty means "the caller chose
	// nothing". Collapsing the two would make excluding nothing impossible.
	exclude := cfg.Exclude
	if exclude == nil {
		exclude = DefaultExclude
	}
	defs, err := editToolDefs(cfg.EditTools)
	if err != nil {
		for _, r := range roots {
			r.h.Close()
		}
		return nil, err
	}
	if cfg.ReadOnly {
		defs = slices.DeleteFunc(defs, writes)
	}
	return &Source{roots: roots, base: len(roots), exclude: exclude, defs: defs, readOnly: cfg.ReadOnly, editTools: cfg.EditTools, seen: newSeenTexts()}, nil
}

// editFor is the edit tools the named connection is offered: its own setting,
// or Config.EditTools when it has none.
func (s *Source) editFor(connection string) []string {
	if own, ok := s.byConnection[connection]; ok {
		return own
	}
	return s.editTools
}

// setConnections records each connection's own edit tools, and widens the
// list to every edit tool some connection is offered.
func (s *Source) setConnections(own map[string][]string) error {
	if len(own) == 0 {
		return nil
	}
	union := slices.Clone(s.editTools)
	for name, want := range own {
		if _, err := editToolDefs(want); err != nil {
			return fmt.Errorf("connection %q: %w", name, err)
		}
		union = append(union, want...)
	}
	if s.editTools == nil {
		union = nil // already every edit tool
	}
	defs, err := editToolDefs(union)
	if err != nil {
		return err
	}
	if s.readOnly {
		return nil
	}
	s.defs, s.byConnection = defs, own
	return nil
}

// toolsFor narrows tools, which come from defs, to what the connection is
// offered. Only the description and schema of edit_file change, so marks a
// wrapper added to the definitions are kept.
func (s *Source) toolsFor(connection string, tools []core.ToolDef) []core.ToolDef {
	want, err := editToolDefs(s.editFor(connection))
	if err != nil {
		return tools
	}
	byName := make(map[string]core.ToolDef, len(want))
	for _, d := range want {
		byName[d.Name] = d
	}
	out := make([]core.ToolDef, 0, len(tools))
	for _, d := range tools {
		w, ok := byName[d.Name]
		if !ok {
			continue
		}
		d.Description, d.InputSchema = w.Description, w.InputSchema
		out = append(out, d)
	}
	return out
}

// Close releases every root directory handle. A long-lived host need not call
// it; it exists so a test or a short-lived process does not leak a descriptor.
func (s *Source) Close() error {
	var firstErr error
	for _, r := range s.rootList() {
		if err := r.h.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// readOnly marks a tool that changes nothing, so read-only-auto and the modes
// above it run it without asking. The writes have no annotation, and a missing
// annotation reads as destructive. Whether a write can be undone depends on a
// checkpoint, and this package does not wire one, so only the wiring can say
// so. Each tool gets a fresh map, since a caller may write into a ToolDef's
// annotations.
func readOnly() map[string]any { return map[string]any{"readOnlyHint": true} }

// writes reports whether the tool can change a file.
func writes(d core.ToolDef) bool {
	ro, _ := d.Annotations["readOnlyHint"].(bool)
	return !ro
}

// editToolDefs is the tool list with the editing tools the config asks for.
func editToolDefs(want []string) ([]core.ToolDef, error) {
	offer := map[string]bool{"edit_file": true, PatchTool: true}
	if want != nil {
		offer = map[string]bool{}
		for _, t := range want {
			if t != "edit_file" && t != EditRanges && t != PatchTool {
				return nil, fmt.Errorf("files: EditTools %q, want edit_file, %s or %s", t, EditRanges, PatchTool)
			}
			offer[t] = true
		}
		if len(offer) == 0 {
			return nil, fmt.Errorf("files: EditTools is empty; leave it nil for both")
		}
	}
	var out []core.ToolDef
	for _, d := range toolDefs() {
		if d.Name == "edit_file" && offer[EditRanges] {
			out = append(out, rangesDef())
		} else if d.Name != "edit_file" || offer["edit_file"] {
			out = append(out, d)
		}
		if d.Name == "edit_file" && offer[PatchTool] {
			out = append(out, patchDef())
		}
	}
	return out, nil
}

// EditRanges in Config.EditTools offers edit_file with more ways to say where
// an edit goes: a range by its first and last lines, or an insert beside a line.
const EditRanges = "edit_ranges"

// rangesDef is edit_file when EditRanges is on.
func rangesDef() core.ToolDef {
	return core.ToolDef{
		Name:  "edit_file",
		Title: "Edit a file",
		Description: "Change parts of a file. Each edit takes `new` and one way to say where it goes: " +
			"`old`, exact text to replace; `from` and `to`, the first and last lines of a range to replace; " +
			"or `after` or `before`, a line to insert next to. Don't repeat text you aren't changing: " +
			"use from and to for a block of more than three lines, and after or before to add lines. " +
			"`old`, `from`, `after` and `before` must each match exactly one place. All edits apply together or none do. " +
			"Pass expect_hash from the read_file that produced your view of the file.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file, relative to the workspace root.",
				},
				"expect_hash": map[string]any{
					"type":        "string",
					"description": "The hash returned by read_file for the content these edits were written against.",
				},
				"edits": map[string]any{
					"type":        "array",
					"minItems":    1,
					"description": "Changes to apply together.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"old": map[string]any{
								"type":        "string",
								"description": "Exact text to replace, such as a word or a line or two. Must appear exactly once. Matched byte-for-byte: whitespace and indentation must be reproduced exactly.",
							},
							"from": map[string]any{
								"type":        "string",
								"description": "The first line of the range to replace, whole and with its indentation. If that line appears more than once, give the lines after it too.",
							},
							"to": map[string]any{
								"type":        "string",
								"description": "The last line of the range, whole and with its indentation. The range ends at the first such line below `from`, and includes it.",
							},
							"after": map[string]any{
								"type":        "string",
								"description": "Insert `new` on the lines below this line. Whole line, with its indentation.",
							},
							"before": map[string]any{
								"type":        "string",
								"description": "Insert `new` on the lines above this line. Whole line, with its indentation.",
							},
							"new": map[string]any{
								"type":        "string",
								"description": "The new text. Empty deletes what `old`, or `from` and `to`, matched.",
							},
						},
						"required": []string{"new"},
					},
				},
			},
			"required": []string{"path", "expect_hash", "edits"},
		},
	}
}

func toolDefs() []core.ToolDef {
	return []core.ToolDef{
		{
			Name:        "read_file",
			Annotations: readOnly(),
			Title:       "Read a file",
			Description: "Read a text file. Returns its content, its line count, and a hash of the whole file. Pass the hash to edit_file as expect_hash, so the edit can't overwrite a change made in between. For a large file, give start_line and end_line to read just that part; the hash is still the whole file's, so it works for an edit.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Path to the file, relative to the workspace root.",
					},
					"start_line": map[string]any{
						"type":        "integer",
						"description": "First line to return, counting from 1. Omit to start at the top.",
					},
					"end_line": map[string]any{
						"type":        "integer",
						"description": "Last line to return, inclusive. Omit to read to the end.",
					},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:  "edit_file",
			Title: "Edit a file",
			Description: "Replace exact snippets of text in a file. Each edit's `old` must appear exactly once; " +
				"include surrounding lines to make it unique. All edits apply together or none do. " +
				"Pass expect_hash from the read_file that produced your view of the file.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Path to the file, relative to the workspace root.",
					},
					"expect_hash": map[string]any{
						"type":        "string",
						"description": "The hash returned by read_file for the content these edits were written against.",
					},
					"edits": map[string]any{
						"type":        "array",
						"minItems":    1,
						"description": "Replacements to apply together.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"old": map[string]any{
									"type":        "string",
									"description": "Exact text to replace. Must appear exactly once. Matched byte-for-byte: whitespace and indentation must be reproduced exactly.",
								},
								"new": map[string]any{
									"type":        "string",
									"description": "Replacement text. Empty deletes the matched text.",
								},
							},
							"required": []string{"old", "new"},
						},
					},
				},
				"required": []string{"path", "expect_hash", "edits"},
			},
		},
		{
			Name:  "write_file",
			Title: "Write a whole file",
			Description: "Create a new file, or replace an existing one entirely. " +
				"Omit expect_hash to create: the call is refused if the path already exists. " +
				"To replace an existing file, pass expect_hash from the read_file that produced your view of it. " +
				"Prefer edit_file for changing part of a file.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Path to the file, relative to the workspace root.",
					},
					"content": map[string]any{
						"type":        "string",
						"description": "The complete new contents of the file.",
					},
					"expect_hash": map[string]any{
						"type":        "string",
						"description": "The hash read_file returned for the content being replaced. Omit only when creating a file that does not exist yet.",
					},
				},
				"required": []string{"path", "content"},
			},
		},
		{
			Name:  "delete_file",
			Title: "Delete a file",
			Description: "Delete a file from the workspace. Requires expect_hash from the read_file that produced your view of it. " +
				"A delete whose hash no longer matches what is on disk is refused, so the call never lands on content nobody looked at. " +
				"To remove text from a file you are keeping, use edit_file instead.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{
						"type":        "string",
						"description": "Path to the file, relative to the workspace root.",
					},
					"expect_hash": map[string]any{
						"type":        "string",
						"description": "The hash read_file returned for the content being deleted.",
					},
				},
				"required": []string{"path", "expect_hash"},
			},
		},
		{
			Name:        "list_files",
			Annotations: readOnly(),
			Title:       "List files",
			Description: "List files in the workspace, recursively. Use this to find what is there before reading or editing.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{
						"type":        "string",
						"description": "Directory to list, relative to the workspace root. Omit for the whole workspace.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": fmt.Sprintf("Maximum paths to return. Default %d. The reply says how many were left out.", defaultListLimit),
					},
				},
			},
		},
		{
			Name:        "search_files",
			Annotations: readOnly(),
			Title:       "Search file contents",
			Description: "Search the workspace for a regular expression, returning matching lines as path:line: text. " +
				"The query is a regex (RE2 syntax): escape it, or pass literal:true, to search for text containing regex characters.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "Regular expression to match against each line.",
					},
					"literal": map[string]any{
						"type":        "boolean",
						"description": "Treat query as plain text rather than a regex. Use this when searching for something containing ( ) [ ] . * + ? | \\ or $.",
					},
					"dir": map[string]any{
						"type":        "string",
						"description": "Directory to search, relative to the workspace root. Omit for the whole workspace.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": fmt.Sprintf("Maximum matches to return. Default %d. The reply says how many were left out.", defaultSearchLimit),
					},
				},
				"required": []string{"query"},
			},
		},
	}
}

// Tools returns the tool definitions, in a stable order.
func (s *Source) Tools(context.Context) ([]core.ToolDef, error) {
	out := make([]core.ToolDef, len(s.defs))
	copy(out, s.defs)
	return out, nil
}

// Call dispatches every tool Tools declares.
//
// A tool that ran and refused reports through ToolResult.IsError, not through
// a returned error. The Runner then feeds the refusal back to the model
// instead of aborting the turn. The model can act on a message like "your
// anchor matched twice, add context". The ToolSource contract reserves a
// returned error for a dispatch that never happened.
func (s *Source) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if s.readOnly && !slices.ContainsFunc(s.defs, func(d core.ToolDef) bool { return d.Name == name }) {
		return toolError(name + " isn't available: this workspace is read-only"), nil
	}
	switch name {
	case "read_file":
		return s.read(ctx, args), nil
	case "edit_file":
		return s.edit(args), nil
	case PatchTool:
		return s.applyPatch(args), nil
	case "write_file":
		return s.write(args), nil
	case "delete_file":
		return s.delete(args), nil
	case "list_files":
		return s.list(ctx, args), nil
	case "search_files":
		return s.search(ctx, args), nil
	default:
		return nil, fmt.Errorf("files: unknown tool %q", name)
	}
}

func (s *Source) read(ctx context.Context, args map[string]any) *core.ToolResult {
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return toolError("read_file needs a path")
	}
	wr, rel, done, err := s.resolveRead(ctx, path, actionRead)
	if err != nil {
		return toolError(err.Error())
	}
	defer done()
	shown := wr.abs(rel)
	// Without the lock, a read between an edit's write and its record would say
	// that somebody else made the edit.
	s.writing.Lock()
	b, err := wr.h.ReadFile(rel)
	if err != nil {
		s.writing.Unlock()
		return toolError(escapeMessage(path, err))
	}
	content := string(b)
	hash := Hash(content)
	s.seen.add(shown, content, s.seen.runningNow())
	s.writing.Unlock()
	lines := strings.SplitAfter(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)

	start, end, ranged := lineRange(args, total)
	if !ranged {
		s.seen.tell(shown, hash)
		return &core.ToolResult{
			Content: []core.Content{{
				Type: "text",
				Text: fmt.Sprintf("path: %s\nhash: %s\nlines: %d\n\n%s", shown, hash, total, content),
			}},
			StructuredContent: map[string]any{"path": shown, "hash": hash, "lines": total, "content": content},
		}
	}
	if start > total {
		return toolError(fmt.Sprintf("start_line %d is past the end of %s, which has %d lines", start, path, total))
	}
	part := strings.Join(lines[start-1:end], "")
	// The hash is for the whole file, and these lines may not be the ones that
	// changed.
	changed := changeReport(s.seen.untold(shown))
	s.seen.tell(shown, hash)
	return &core.ToolResult{
		Content: []core.Content{{
			Type: "text",
			Text: fmt.Sprintf("path: %s\nhash: %s (whole file)\nlines: %d-%d of %d%s\n\n%s", shown, hash, start, end, total, changed, part),
		}},
		StructuredContent: map[string]any{"path": shown, "hash": hash, "lines": total, "start_line": start, "end_line": end, "content": part},
	}
}

// lineRange reads read_file's start_line and end_line, clamped to the file.
// ranged is false when neither was given, so a plain read keeps returning the
// whole file. An end before the start reads one line, the start.
func lineRange(args map[string]any, total int) (start, end int, ranged bool) {
	s, hasStart := intArg(args, "start_line")
	e, hasEnd := intArg(args, "end_line")
	if !hasStart && !hasEnd {
		return 0, 0, false
	}
	start, end = 1, total
	if hasStart && s > 1 {
		start = s
	}
	if hasEnd && e < total {
		end = e
	}
	if end < start {
		end = start
	}
	if end > total {
		end = total
	}
	return start, end, true
}

func intArg(args map[string]any, name string) (int, bool) {
	switch v := args[name].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	}
	return 0, false
}

func (s *Source) edit(args map[string]any) *core.ToolResult {
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return toolError("edit_file needs a path")
	}
	expect, ok := args["expect_hash"].(string)
	if !ok || expect == "" {
		return toolError("edit_file needs expect_hash; read the file first and pass the hash it returned")
	}
	hunks, err := s.parseHunks(args["edits"])
	if err != nil {
		return toolError(err.Error())
	}
	wr, rel, err := s.resolveWrite(path)
	if err != nil {
		return toolError(err.Error())
	}

	s.writing.Lock()
	defer s.writing.Unlock()
	abs := wr.abs(rel)
	for range maxEditTries {
		info, err := wr.h.Stat(rel)
		if err != nil {
			return toolError(escapeMessage(path, err))
		}
		b, err := wr.h.ReadFile(rel)
		if err != nil {
			return toolError(escapeMessage(path, err))
		}
		current := string(b)
		s.seen.add(abs, current, s.seen.runningNow())
		versions, err := s.sinceHash(abs, current, expect)
		if err != nil {
			return toolError(fmt.Sprintf("%s: %v; re-read it before editing", path, err))
		}
		base := versions[0].text
		placed, err := place(base, hunks)
		if err != nil {
			return toolError(fmt.Sprintf("%s: %v", path, err))
		}
		placed, clash := rebase(base, current, placed)
		if len(clash) > 0 {
			s.seen.tell(abs, Hash(current))
			return toolError(fmt.Sprintf("%s: %s", path, clashReport(versions, current, clash)))
		}
		out := splice(current, placed)
		err = s.replaceFile(wr, rel, current, out, info.Mode().Perm())
		if errors.Is(err, errMoved) {
			continue
		}
		if err != nil {
			return toolError(fmt.Sprintf("cannot write %s: %v", path, err))
		}
		hash := Hash(out)
		s.seen.add(abs, out, byAgent)
		s.seen.tell(abs, hash)
		versions = append(versions, fileVersion{hash: hash, text: out, by: byAgent})
		return &core.ToolResult{
			Content: []core.Content{{
				Type: "text",
				Text: fmt.Sprintf("edited %s, %d edit(s) applied\nhash: %s%s%s", abs, len(hunks), hash, placeReport(current, hunks, placed), changeReport(versions)),
			}},
			StructuredContent: map[string]any{"path": abs, "hash": hash, "edits": len(hunks)},
		}
	}
	return toolError(fmt.Sprintf("%s: not edited, because the file kept changing. Read it again, then retry.", path))
}

// maxEditTries caps how often one edit starts over on a file that keeps changing.
const maxEditTries = 5

// placeReport says which lines each from/to edit replaced. The model gave only
// the two ends, so a range that ended early shows up here. It also says when
// an insert had no text, since that edit changed nothing.
func placeReport(src string, hunks []hunk, placed []span) string {
	var b strings.Builder
	for i, h := range hunks {
		if h.insertsNothing() {
			fmt.Fprintf(&b, "\nedit %d inserted nothing: its `new` is empty", i+1)
			continue
		}
		if h.From == "" {
			continue
		}
		old := trimNewline(src[placed[i].start:placed[i].end])
		first := strings.Count(src[:placed[i].start], "\n") + 1
		last := first + strings.Count(old, "\n")
		fmt.Fprintf(&b, "\nedit %d replaced old lines %d-%d", i+1, first, last)
		if rest := strings.TrimPrefix(src[placed[i].start+len(old):], "\n"); rest != "" {
			next, _, _ := strings.Cut(rest, "\n")
			fmt.Fprintf(&b, "; the next line is %s", quote(next))
		}
	}
	return b.String()
}

// write replaces a file's entire contents, or creates it.
//
// expect_hash tells the two cases apart, and there is no separate flag. No
// call can spell "overwrite whatever is there".
//
//	no expect_hash  -> create; refused if the path exists
//	expect_hash set -> replace, only if the content still hashes to it
//
// edit_file exists to stop a change from being applied to content that nobody
// looked at. A create-or-overwrite mode would defeat the whole module. A
// write_file that clobbered on request would be the same hole with a
// different name, and a model that found anchor matching awkward would use it.
func (s *Source) write(args map[string]any) *core.ToolResult {
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return toolError("write_file needs a path")
	}
	content, ok := args["content"].(string)
	if !ok {
		return toolError("write_file needs content (pass an empty string to write an empty file)")
	}
	expect, _ := args["expect_hash"].(string)

	wr, rel, err := s.resolveWrite(path)
	if err != nil {
		return toolError(err.Error())
	}
	s.writing.Lock()
	defer s.writing.Unlock()

	old := ""
	info, statErr := wr.h.Stat(rel)
	switch {
	case statErr == nil && !info.Mode().IsRegular():
		return toolError(fmt.Sprintf("refusing %s: it is not a regular file", path))

	case statErr == nil && expect == "":
		return toolError(fmt.Sprintf(
			"refusing %s: it already exists. Read it first and pass expect_hash to replace it, or use edit_file to change part of it.", path))

	case statErr == nil:
		b, err := wr.h.ReadFile(rel)
		if err != nil {
			return toolError(escapeMessage(path, err))
		}
		old = string(b)
		if got := Hash(old); got != expect {
			return toolError(fmt.Sprintf(
				"%s: %v: expected %s, found %s; re-read it before writing%s", path, errStale, expect, got, s.changedSince(wr.abs(rel), old, expect)))
		}

	case !errors.Is(statErr, os.ErrNotExist):
		// A path that escapes the root ends up here, not in the create
		// branch, so a refusal is never mistaken for "does not exist yet".
		return toolError(escapeMessage(path, statErr))

	case expect != "":
		return toolError(fmt.Sprintf(
			"refusing %s: expect_hash was given but the file does not exist. Omit it to create the file.", path))
	}

	mode := os.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	}
	// Creating a file in a directory that does not exist yet is an ordinary
	// thing to want, and MkdirAll goes through the root so it cannot climb
	// out. Only reached on the create path: replacing a file means its
	// directory is already there.
	if dir := filepath.Dir(rel); statErr != nil && dir != "." {
		if err := wr.h.MkdirAll(dir, 0o755); err != nil {
			return toolError(escapeMessage(path, err))
		}
	}
	if statErr == nil {
		err = s.replaceFile(wr, rel, old, content, mode)
	} else {
		err = s.writeThroughRoot(wr, rel, content, mode)
	}
	if errors.Is(err, errMoved) {
		return toolError(fmt.Sprintf("%s: %v; re-read it before writing", path, errStale))
	}
	if err != nil {
		return toolError(fmt.Sprintf("cannot write %s: %v", path, err))
	}
	s.seen.add(wr.abs(rel), content, byAgent)
	s.seen.tell(wr.abs(rel), Hash(content))

	verb := "created"
	if statErr == nil {
		verb = "replaced"
	}
	hash := Hash(content)
	return &core.ToolResult{
		Content: []core.Content{{
			Type: "text",
			Text: fmt.Sprintf("%s %s, %d byte(s)\nhash: %s", verb, wr.abs(rel), len(content), hash),
		}},
		StructuredContent: map[string]any{"path": wr.abs(rel), "hash": hash, "bytes": len(content), "created": statErr != nil},
	}
}

// delete removes a file, but only the content the caller says it is removing.
//
// expect_hash is always required. write_file can skip it to create a file,
// but a delete has no harmless mode, so it only removes content that still
// hashes to what the caller read.
//
// Undo is ext/checkpoint's job. It snapshots the file before dispatch, so
// surfaces declares delete_file with the same WriteSpec as the writes.
func (s *Source) delete(args map[string]any) *core.ToolResult {
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return toolError("delete_file needs a path")
	}
	expect, ok := args["expect_hash"].(string)
	if !ok || expect == "" {
		return toolError("delete_file needs expect_hash; read the file first and pass the hash it returned")
	}

	wr, rel, err := s.resolveWrite(path)
	if err != nil {
		return toolError(err.Error())
	}
	s.writing.Lock()
	defer s.writing.Unlock()

	// Stat before ReadFile, so a directory or a symlink is named as what it
	// is. Reading one first fails too, but with a message about the read.
	// That message would invite the caller to fix a hash that was never the
	// problem.
	info, err := wr.h.Stat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return toolError(fmt.Sprintf("cannot delete %s: it does not exist", path))
	}
	if err != nil {
		return toolError(escapeMessage(path, err))
	}
	if !info.Mode().IsRegular() {
		return toolError(fmt.Sprintf("refusing %s: it is not a regular file", path))
	}

	b, err := wr.h.ReadFile(rel)
	if err != nil {
		return toolError(escapeMessage(path, err))
	}
	if got := Hash(string(b)); got != expect {
		return toolError(fmt.Sprintf(
			"%s: %v: expected %s, found %s; re-read it before deleting%s", path, errStale, expect, got, s.changedSince(wr.abs(rel), string(b), expect)))
	}

	// Remove through the root handle, so the unlink cannot be redirected at a
	// component outside it. There is no temp-file-and-rename for an unlink:
	// the removal is the single syscall that either happened or did not.
	if err := wr.h.Remove(rel); err != nil {
		return toolError(fmt.Sprintf("cannot delete %s: %v", path, err))
	}
	s.seen.remove(wr.abs(rel))

	return &core.ToolResult{
		Content: []core.Content{{
			Type: "text",
			Text: fmt.Sprintf("deleted %s, %d byte(s)", wr.abs(rel), len(b)),
		}},
		StructuredContent: map[string]any{"path": wr.abs(rel), "bytes": len(b), "deleted": true},
	}
}

// parseHunks converts the edits argument, which arrives as decoded JSON, into
// hunks. A malformed edits list is reported, not silently skipped. Imagine the
// model believes it made an edit that never applied. That is the same class of
// failure as a stale write.
func (s *Source) parseHunks(raw any) ([]hunk, error) {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf("edit_file needs a non-empty edits array")
	}
	some, every := s.takesRanges()
	hunks := make([]hunk, 0, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("edit %d is not an object", i)
		}
		old, ok := m["old"].(string)
		h := hunk{Old: old}
		if every || some && hasAnchor(m) {
			var err error
			if h, err = parseAnchor(m); err != nil {
				return nil, fmt.Errorf("edit %d %w", i, err)
			}
		} else if !ok {
			return nil, fmt.Errorf("edit %d has no `old` string", i)
		}
		// A missing `new` is a deletion, which is a legitimate edit, so it is
		// not required to be present. A non-string `new` is still malformed.
		nw, _ := m["new"].(string)
		if v, present := m["new"]; present {
			if _, isString := v.(string); !isString && v != nil {
				return nil, fmt.Errorf("edit %d has a non-string `new`", i)
			}
		}
		h.New = nw
		hunks = append(hunks, h)
	}
	return hunks, nil
}

// takesRanges reports whether edit_file takes ranges and inserts for some
// connection, and whether it does for every one. A call doesn't say which
// connection made it. So when only some do, an edit counts as a range or an
// insert if it uses one of those keys, and otherwise a mistake is reported in
// terms of old and new.
func (s *Source) takesRanges() (some, every bool) {
	some = slices.Contains(s.editTools, EditRanges)
	every = some
	for _, want := range s.byConnection {
		r := slices.Contains(want, EditRanges)
		some, every = some || r, every && r
	}
	return some, every
}

// hasAnchor reports whether an edit uses a key only EditRanges offers.
func hasAnchor(m map[string]any) bool {
	for _, k := range []string{"from", "to", "after", "before"} {
		if v := m[k]; v != nil && v != "" {
			return true
		}
	}
	return false
}

// parseAnchor reads where an edit goes. An empty or null key counts as absent,
// since some models fill in every key of a schema.
func parseAnchor(m map[string]any) (hunk, error) {
	var h hunk
	var set []string
	for _, k := range []struct {
		name string
		into *string
	}{{"old", &h.Old}, {"from", &h.From}, {"to", &h.To}, {"after", &h.After}, {"before", &h.Before}} {
		v, _ := m[k.name].(string)
		if _, isString := m[k.name].(string); !isString && m[k.name] != nil {
			return hunk{}, fmt.Errorf("has a non-string `%s`", k.name)
		}
		if v != "" {
			*k.into = v
			set = append(set, "`"+k.name+"`")
		}
	}
	switch {
	case h.From != "" && h.To == "":
		return hunk{}, errors.New("has `from` and no `to`; give the last line of the range, or the same line for one line")
	case h.To != "" && h.From == "":
		return hunk{}, errors.New("has `to` and no `from`; give the first line of the range")
	case len(set) > 1 && !(len(set) == 2 && h.From != ""):
		return hunk{}, fmt.Errorf("has %s; give one of `old`, `from` with `to`, `after` or `before`", strings.Join(set, " and "))
	case len(set) == 0:
		if _, ok := m["old"].(string); !ok {
			return hunk{}, errors.New("says no place: give `old`, `from` with `to`, `after` or `before`")
		}
	}
	return h, nil
}

// resolve maps a caller-supplied path to the root that contains it and the
// path relative to that root, refusing anything that falls outside every root.
//
// An absolute path is matched against each root in turn. A relative path
// resolves against the primary root, so a single-root workspace behaves
// exactly as it did before there were several.
//
// Matching uses the cleaned path text, and it decides only WHICH root handle
// to use. The handle then does the real containment work at open time, so a
// symlink pointing out of a root is still refused even though its path text
// looked fine here. See NewSource for why that split matters.
func (s *Source) resolve(path string) (*workspaceRoot, string, error) {
	if path == "" {
		return nil, "", fmt.Errorf("empty path")
	}
	roots := s.rootList()
	path = agent.ExpandHome(path)
	clean := filepath.Clean(path)
	leaves := clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator))
	if leaves {
		// ../fix/a.go leaves the first root and can land in another one.
		clean = filepath.Join(roots[0].path, clean)
	}
	if leaves || filepath.IsAbs(path) {
		for _, r := range roots {
			rel, err := filepath.Rel(r.path, clean)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			return r, rel, nil
		}
		return nil, "", fmt.Errorf("refusing %s: outside every workspace root", path)
	}
	return roots[0], clean, nil
}

// resolveWrite is resolve for a tool that changes a file. No policy opens the
// outside to a write, so the refusal says what would.
func (s *Source) resolveWrite(path string) (*workspaceRoot, string, error) {
	wr, rel, err := s.resolve(path)
	if err != nil {
		return nil, "", fmt.Errorf("%w. Its folder has to be added to the session before you can change it", err)
	}
	if insideGit(wr, rel) {
		return nil, "", fmt.Errorf("refusing %s: it is git's own data, and git runs the hooks and config there. Change it with a git command", path)
	}
	return wr, rel, nil
}

// insideGit reports whether a path in wr is a repository's .git or below it.
// It follows symlinks as far as the path exists, since a link in the
// workspace can point there. Case doesn't matter, because .GIT is the same
// directory on a Mac.
func insideGit(wr *workspaceRoot, rel string) bool {
	paths := []string{rel}
	for dir, rest := filepath.Dir(rel), filepath.Base(rel); ; dir, rest = filepath.Dir(dir), filepath.Join(filepath.Base(dir), rest) {
		if real, err := filepath.EvalSymlinks(wr.abs(dir)); err == nil {
			// A root can itself be below a .git, so only the part inside it counts.
			if top, err := filepath.EvalSymlinks(wr.path); err == nil {
				if in, err := filepath.Rel(top, real); err == nil {
					paths = append(paths, filepath.Join(in, rest))
				}
			}
			break
		}
		if dir == "." || dir == string(filepath.Separator) {
			break
		}
	}
	for _, p := range paths {
		for _, part := range strings.Split(p, string(filepath.Separator)) {
			if strings.EqualFold(part, ".git") {
				return true
			}
		}
	}
	return false
}

// abs renders a resolved path back to the model. Results are absolute because
// a bare relative path is ambiguous once there is more than one root: two
// repositories can both hold src/main.go. If the model cannot resolve a path
// unambiguously, it will read the file from the wrong tree.
func (r *workspaceRoot) abs(rel string) string { return filepath.Join(r.path, rel) }

// escapeMessage renders a filesystem error for the model, translating
// os.Root's containment refusal into the same sentence resolve produces.
//
// The standard library exports no sentinel for it, so this matches on the
// message os.Root produces. A missed match degrades to the raw error, which is
// already self-explanatory ("path escapes from parent"); it does not become an
// allowed operation, because the refusal happened in os.Root regardless.
func escapeMessage(path string, err error) string {
	if strings.Contains(err.Error(), "escapes from parent") {
		return fmt.Sprintf("refusing %s: outside every workspace root", path)
	}
	return fmt.Sprintf("cannot access %s: %v", path, err)
}

// writeThroughRoot replaces a file's contents via a temp file and a rename,
// both inside the root, so a failure partway through leaves the original
// intact rather than truncated. The engine guarantees all-or-nothing for the
// edit; this is the same promise at the filesystem.
//
// The mode is applied to the open descriptor rather than by path. Chmod by
// name is a second resolution of that name and is documented as racy even on
// os.Root; fchmod on a descriptor we just created with O_EXCL cannot be
// redirected at anything else. It also restores bits the umask cleared at
// create time.
func (s *Source) writeThroughRoot(wr *workspaceRoot, rel, content string, mode os.FileMode) error {
	return s.writeTemp(wr, rel, content, mode, nil)
}

// errMoved means a file changed while its replacement was being written.
var errMoved = errors.New("the file changed again")

// replaceFile is writeThroughRoot for a file that must still hold old. It looks
// right before the rename and returns errMoved when the file has changed. The
// filesystem has no compare-and-swap, so a save between that look and the
// rename is still lost.
func (s *Source) replaceFile(wr *workspaceRoot, rel, old, content string, mode os.FileMode) error {
	return s.writeTemp(wr, rel, content, mode, func() error {
		b, err := wr.h.ReadFile(rel)
		if err != nil {
			return err
		}
		if string(b) != old {
			return errMoved
		}
		return nil
	})
}

// writeTemp does the work of writeThroughRoot. A non-nil check runs before the
// rename, and its error stops the write.
func (s *Source) writeTemp(wr *workspaceRoot, rel, content string, mode os.FileMode, check func() error) error {
	dir := filepath.Dir(rel)
	var f *os.File
	var tmp string
	for attempt := 0; ; attempt++ {
		tmp = filepath.Join(dir, fmt.Sprintf(".files-%d.tmp", rand.Uint64()))
		var err error
		f, err = wr.h.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) || attempt >= 10 {
			return err
		}
	}
	defer wr.h.Remove(tmp)

	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	return wr.h.Rename(tmp, rel)
}

func toolError(msg string) *core.ToolResult {
	return &core.ToolResult{
		Content: []core.Content{{Type: "text", Text: msg}},
		IsError: true,
	}
}

// PathArg returns a call's `path` argument exactly as the model sent it.
// For these tools the path is usually relative to the workspace root, and
// PathArg does not resolve it. So it is the wrong Paths function for a
// checkpoint WriteSpec. The checkpoint refuses a relative path with an
// error. Before issue 69 it resolved the path against
// the process's working directory and snapshotted a different file. Use
// Extension.WritePaths, which resolves the way the tools do.
//
// Both are plain functions rather than WriteSpecs so that this package does
// not import the checkpoint package and checkpoint does not import this one.
// The two features compose at the wiring layer, keyed by tool name.
func PathArg(args map[string]any) []string {
	p, ok := args["path"].(string)
	if !ok || p == "" {
		return nil
	}
	return []string{p}
}

var _ agent.ToolSource = (*Source)(nil)
