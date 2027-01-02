package files

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// Extension contributes the file tools and the prompt that tells a model how
// to drive them.
//
// The two come together because neither works alone. The tools refuse an edit
// whose anchor is not unique. A model that has not been told so will keep
// sending single-word anchors and keep being refused. Registering the tools
// without the prompt would ship a mechanism, and the model could learn its
// contract only by failing.
type Extension struct {
	host.BaseExtension
	src *Source
	// active names the current connection. Nil without connections.
	active func() string
}

// New builds the extension. Config.Roots confines every path the tools will
// touch and is required.
func New(cfg Config) (*Extension, error) {
	src, err := NewSource(cfg)
	if err != nil {
		return nil, err
	}
	return &Extension{src: src}, nil
}

// Name identifies the extension, and is the source id its tools register
// under.
func (e *Extension) Name() string { return "files" }

// Tools returns the workspace tool set. It holds read_file, write_file,
// delete_file, list_files and search_files, plus edit_file, apply_patch or
// both, as Config.EditTools chooses.
func (e *Extension) Tools() (agent.ToolSource, error) { return e.src, nil }

// SetConnections implements host.ConnectionTools. A connection with its own
// EditTools is offered those in place of Config.EditTools. It returns an error
// for a value Config.EditTools would refuse.
func (e *Extension) SetConnections(conns map[string]host.ConnectionConfig, active func() string) error {
	own := map[string][]string{}
	for name, c := range conns {
		if c.EditTools != nil {
			own[name] = c.EditTools
		}
	}
	e.active = active
	return e.src.setConnections(own)
}

// ToolsFor implements host.ConnectionTools.
func (e *Extension) ToolsFor(connection string, tools []core.ToolDef) []core.ToolDef {
	return e.src.toolsFor(connection, tools)
}

// WritePaths reports which files a writing call is about to touch. It returns
// the absolute paths that the tool itself will write. A checkpoint or
// language-server WriteSpec should use it as the Paths function for these
// tools.
//
//	checkpoint.WriteSpec{Tool: "edit_file", Paths: fx.WritePaths}
//
// A relative path resolves against the workspace roots exactly as the tools
// resolve it, and never against the process's working directory. So wherever
// the process was started, the snapshot covers the file that the write
// changes. The tools refuse a path that is empty or outside every root.
// WritePaths returns nothing for such a path, since that call writes nothing.
func (e *Extension) WritePaths(args map[string]any) []string {
	if _, ok := args["input"].(string); ok {
		// apply_patch: every file the patch touches, both ends of a move.
		return e.src.patchPaths(args)
	}
	p, ok := args["path"].(string)
	if !ok {
		return nil
	}
	r, rel, err := e.src.resolve(p)
	if err != nil {
		return nil
	}
	return []string{r.abs(rel)}
}

// StepStages tells the main agent which files it has seen changed on disk, before
// its next model call. See note.
func (e *Extension) StepStages() []agent.StepStage {
	return []agent.StepStage{{
		Name:  "files.changes",
		Scope: agent.ScopeSession,
		Run: func(_ context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			if note := e.src.note(v.Messages); note != "" {
				v.Messages = append(slices.Clip(v.Messages), agent.Message{Role: agent.RoleSystem, Text: note})
			}
			return v, nil
		},
	}}
}

// Middleware looks at the files before and after each call that may write, so a
// change made by a command or a formatter is told apart from one made between
// two calls.
func (e *Extension) Middleware() []agent.ToolMiddleware {
	return []agent.ToolMiddleware{e.src.watch}
}

// PromptSections states the edit discipline the tools enforce, for the edit
// tools the active connection is offered. The prompt is built once per turn,
// so a step routed to another connection keeps it, and that model learns its
// edit tools from their descriptions.
func (e *Extension) PromptSections() []host.PromptSection {
	return []host.PromptSection{host.PromptSectionFunc(func(context.Context) string {
		connection := ""
		if e.active != nil {
			connection = e.active()
		}
		offered := map[string]bool{}
		for _, d := range e.src.toolsFor(connection, e.src.defs) {
			offered[d.Name] = true
		}
		var b strings.Builder
		if e.src.readOnly {
			b.WriteString("## Reading files\nYou can read this workspace, and you can't change it.\n")
		} else {
			b.WriteString("## Editing files\n")
		}
		if offered["edit_file"] {
			b.WriteString(`
Read a file before editing it, and pass the hash read_file returned as expect_hash.
If the file changed after you read it, the edit still runs when its own lines are
the same, and the result lists what changed elsewhere. An edit to lines that
changed is refused, and the refusal shows them. Somebody made that change while
you worked. Keep it, and redo your edit around it.

`)
			if slices.Contains(e.src.editFor(connection), EditRanges) {
				b.WriteString(`Write only the text that changes. To replace a block of more than three lines, give
its first and last lines as ` + "`from` and `to`" + `, not the whole block as ` + "`old`" + `. To add
lines, give the line next to them as ` + "`after` or `before`" + `. Use ` + "`old`" + ` for a small exact
replacement. An anchor is matched byte for byte, including indentation, and must
appear exactly once in the file. If it appears more than once the edit is refused
rather than applied to a guess: add the next line until it is unique. All edits
in one call apply together or none do.
`)
			} else {
				b.WriteString(`Each edit replaces an exact snippet. The text in ` + "`old`" + ` must appear exactly once in
the file and is matched byte for byte, including indentation. If it appears more
than once the edit is refused rather than applied to a guess: add surrounding
lines until it is unique. All edits in one call apply together or none do.
`)
			}
		}
		if offered[PatchTool] {
			b.WriteString(`
apply_patch changes several files in one call, in the *** Begin Patch format its
description shows. Read the files first, and give each hunk a few unchanged lines
of context so it is found by content. A hunk that doesn't match fails the whole
patch and no file changes: read the file again and send a corrected patch.
`)
		}
		b.WriteString(`
For a large file, read the part you need with start_line and end_line instead of
the whole thing; read_file reports how many lines a file has.`)
		if offered["edit_file"] {
			b.WriteString(" The hash is always\nthe whole file's, so a partial read is enough to edit with.")
		}
		return b.String()
	})}
}

// ApprovalRenderers shows an edit as the change it makes, rather than as its
// arguments.
//
// The default host prompt renders a call's JSON trimmed to 200 characters.
// That suits most tools. Their arguments are an opaque payload, and the
// question is really "do you trust this tool with roughly this". For an edit
// the arguments ARE the change. 200 characters of JSON cuts off the one thing
// the user is asked to judge, and the user ends up approving a diff they could
// not read.
func (e *Extension) ApprovalRenderers() []host.ApprovalRenderer {
	return []host.ApprovalRenderer{e.renderEditApproval}
}

// ApprovalChoosers lets the user approve an edit one hunk at a time.
func (e *Extension) ApprovalChoosers() []host.ApprovalChooser {
	return []host.ApprovalChooser{e.chooseHunks}
}

// chooseHunks claims an edit_file call with two or more hunks and asks about
// each one in a single form, with every hunk ticked at first. The call that
// runs then holds only the hunks still ticked. Partial application needs
// nothing more than leaving hunks out. edit.Apply resolves every anchor
// against the original content. So the kept hunks go exactly where they would
// have gone with the others present, and expect_hash still describes the
// file.
//
// chooseHunks leaves a one-hunk edit to the plain ask, because yes or no is
// the whole question there. It also leaves calls whose arguments do not
// parse, for the same reason that renderEditApproval declines them.
func (e *Extension) chooseHunks(ctx context.Context, info agent.ToolCallInfo, present agent.ElicitationUI) (agent.Choice, error) {
	if info.Call.Name != "edit_file" {
		return agent.Choice{}, nil
	}
	args := map[string]any{}
	if err := json.Unmarshal(info.Call.Args.Raw(), &args); err != nil {
		return agent.Choice{}, nil
	}
	path, _ := args["path"].(string)
	items, _ := args["edits"].([]any)
	hunks, err := e.src.parseHunks(args["edits"])
	if path == "" || err != nil || len(hunks) < 2 {
		return agent.Choice{}, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Apply %d changes to %s? Untick any you don't want.\n", len(hunks), path)
	src := e.content(args, hunks)
	props := map[string]any{}
	keys := make([]string, len(hunks))
	width := len(strconv.Itoa(len(hunks)))
	for i, h := range hunks {
		// Zero-padded so a surface that orders fields by name, as the
		// terminal does, still shows change 10 after change 9.
		keys[i] = fmt.Sprintf("change_%0*d", width, i+1)
		props[keys[i]] = map[string]any{"type": "boolean", "title": fmt.Sprintf("Apply change %d", i+1), "default": true}
		fmt.Fprintf(&b, "\nChange %d:\n", i+1)
		writeHunk(&b, src, h)
	}
	schema, err := json.Marshal(map[string]any{"type": "object", "properties": props})
	if err != nil {
		return agent.Choice{}, err
	}
	res, err := present(ctx, core.ElicitationRequest{Message: b.String(), RequestedSchema: schema})
	if err != nil {
		return agent.Choice{}, err
	}
	if res.Action != "accept" {
		return agent.Choice{Claimed: true}, nil
	}

	var kept []any
	var declined []string
	for i, k := range keys {
		// Absent means approved. A surface that shows only accept and decline
		// sends no fields, and its user accepted the whole edit.
		if v, ok := res.Content[k].(bool); ok && !v {
			declined = append(declined, strconv.Itoa(i+1))
			continue
		}
		kept = append(kept, items[i])
	}
	switch {
	case len(declined) == 0:
		return agent.Choice{Claimed: true, Approved: true}, nil
	case len(kept) == 0:
		return agent.Choice{Claimed: true, Note: fmt.Sprintf("the user declined all %d changes to %s", len(hunks), path)}, nil
	}
	args["edits"] = kept
	narrowed, err := core.MarshalRawJSON(args)
	if err != nil {
		return agent.Choice{}, err
	}
	return agent.Choice{
		Claimed:  true,
		Approved: true,
		Args:     narrowed,
		Note: fmt.Sprintf("The user declined change %s of the %d you proposed to %s, so only the other %d were sent. Tell the user which changes were left out.",
			strings.Join(declined, ", "), len(hunks), path, len(kept)),
	}, nil
}

// renderEditApproval claims edit_file, write_file and delete_file, and
// declines everything else so the default still covers tools this package
// does not own.
func (e *Extension) renderEditApproval(_ context.Context, info agent.ToolCallInfo) (string, bool) {
	args := map[string]any{}
	if raw := info.Call.Args.Raw(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			// When the arguments do not parse, the generic rendering is the
			// honest one. It shows the raw text instead of a summary built
			// from a guess.
			return "", false
		}
	}
	if info.Call.Name == PatchTool {
		return renderPatchApproval(args)
	}
	path, _ := args["path"].(string)
	if path == "" {
		return "", false
	}

	switch info.Call.Name {
	case "edit_file":
		hunks, err := e.src.parseHunks(args["edits"])
		if err != nil || len(hunks) == 0 {
			return "", false
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Apply %d change(s) to %s?\n", len(hunks), path)
		src := e.content(args, hunks)
		for _, h := range hunks {
			b.WriteString("\n")
			writeHunk(&b, src, h)
		}
		return b.String(), true

	case "write_file":
		content, ok := args["content"].(string)
		if !ok {
			return "", false
		}
		shown := fmt.Sprintf("%d bytes, %d lines", len(content), strings.Count(content, "\n")+1)
		if _, replacing := args["expect_hash"].(string); replacing {
			return fmt.Sprintf("Replace %s (%s)?\n\n%s", path, shown, indent(preview(content))), true
		}
		// Without expect_hash the write is a create, and creates are refused
		// on an existing path. Approving that prompt cannot make the call
		// run. So the prompt says what will happen, and does not ask for a
		// verdict on a write that will be refused anyway.
		if e.writeTargetExists(path) {
			return fmt.Sprintf("Write %s (%s)?\n\nThe file already exists, so this write will be refused: replacing it needs expect_hash from read_file. edit_file changes part of it without one.\n\n%s",
				path, shown, indent(preview(content))), true
		}
		return fmt.Sprintf("Create %s (%s)?\n\n%s", path, shown, indent(preview(content))), true

	case "delete_file":
		// No diff to show, since the content isn't in the arguments.
		return fmt.Sprintf("Delete %s?\n\nThe file is removed from the workspace.", path), true
	}
	return "", false
}

// renderPatchApproval shows a patch file by file: what is added, deleted,
// moved, and each hunk of an update as removed and added lines. A patch that
// doesn't parse falls back to the generic rendering, which shows the raw text.
func renderPatchApproval(args map[string]any) (string, bool) {
	text, _ := args["input"].(string)
	patches, err := parsePatch(text)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Apply this patch to %d file(s)?\n", len(patches))
	for _, fp := range patches {
		b.WriteString("\n")
		switch fp.Kind {
		case kindAdd:
			fmt.Fprintf(&b, "Add %s:\n%s\n", fp.Path, indent(preview(strings.TrimRight(fp.Content, "\n"))))
		case kindDelete:
			fmt.Fprintf(&b, "Delete %s\n", fp.Path)
		case kindUpdate:
			if fp.MoveTo != "" {
				fmt.Fprintf(&b, "Move %s to %s\n", fp.Path, fp.MoveTo)
			} else {
				fmt.Fprintf(&b, "Change %s\n", fp.Path)
			}
			for _, c := range fp.Chunks {
				writeDiff(&b, strings.Join(c.Old, "\n"), strings.Join(c.New, "\n"))
			}
		}
	}
	return strings.TrimRight(b.String(), "\n"), true
}

// writeTargetExists reports whether something already exists on disk at the
// path that write_file names. The answer decides between a create and a
// replacement.
//
// The tools refuse a write to a directory with their own message, so this
// counts only a non-directory. If the path cannot be resolved or stat'd, it is
// reported as not existing. The prompt is a summary, and it must not claim
// more than the write itself can know.
func (e *Extension) writeTargetExists(path string) bool {
	wr, rel, err := e.src.resolve(path)
	if err != nil {
		return false
	}
	info, err := wr.h.Stat(rel)
	return err == nil && !info.IsDir()
}

// content returns the text the call's hunks were written against. It returns ""
// when the edit would be refused now: the file can't be read, or the lines the
// hunks touch aren't the ones the agent saw. A change elsewhere in the file
// doesn't matter, since the lines in the prompt are still the ones that go.
func (e *Extension) content(args map[string]any, hunks []hunk) string {
	path, _ := args["path"].(string)
	wr, rel, err := e.src.resolve(path)
	if err != nil {
		return ""
	}
	b, err := wr.h.ReadFile(rel)
	if err != nil {
		return ""
	}
	current := string(b)
	expect, _ := args["expect_hash"].(string)
	versions, err := e.src.sinceHash(wr.abs(rel), current, expect)
	if err != nil {
		return ""
	}
	base := versions[0].text
	if placed, err := place(base, hunks); err == nil {
		if _, clash := rebase(base, current, placed); len(clash) > 0 {
			return ""
		}
	}
	return base
}

// writeHunk renders one change to src. A range shows every line it replaces,
// since the call holds only the two ends. When the range isn't in src, the
// edit will be refused, and the prompt shows the ends the call gave.
func writeHunk(b *strings.Builder, src string, h hunk) {
	switch {
	case h.From != "":
		old := trimNewline(h.From) + "\n…\n" + h.To
		if sp, err := h.locate(src); err == nil {
			old = src[sp.start:sp.end]
		}
		writeDiff(b, old, h.New)
	case h.insertsNothing():
		b.WriteString("  (inserts nothing)\n")
	case h.After != "":
		b.WriteString(host.FenceDiff(diffLines("    ", h.After) + diffLines("  + ", h.New)))
	case h.Before != "":
		b.WriteString(host.FenceDiff(diffLines("  + ", h.New) + diffLines("    ", h.Before)))
	default:
		writeDiff(b, h.Old, h.New)
	}
}

// diffLines puts mark in front of each line of text.
func diffLines(mark, text string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		b.WriteString(mark + line + "\n")
	}
	return b.String()
}

// writeDiff renders one hunk as removed and added lines, fenced so a browser
// colors them.
func writeDiff(b *strings.Builder, old, nw string) {
	d := diffLines("  - ", old)
	if nw != "" {
		d += diffLines("  + ", nw)
	}
	b.WriteString(host.FenceDiff(d))
}

// preview caps a whole-file write at a readable length. The renderer decides
// its own truncation here, and the seam exists to allow that. An opaque
// payload and a diff need different caps.
func preview(s string) string {
	const maxLines = 40
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n… %d more line(s)", len(lines)-maxLines)
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

var (
	_ host.Extension       = (*Extension)(nil)
	_ host.ConnectionTools = (*Extension)(nil)
)
