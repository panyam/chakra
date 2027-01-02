package surfaces

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/agentsmd"
	"github.com/panyam/chakra/ext/checkpoint"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/ext/git"
	"github.com/panyam/chakra/ext/lsp"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

// WorkspaceConfig describes the workspace tool set a surface exposes.
//
// WorkspaceConfig lives here, not in host. ext/files imports host for its
// approval renderer, so host cannot import the extensions back. agentchat and
// agentweb need identical wiring. One mistake in that wiring fails silently
// (see WorkspaceExtensions), so the wiring is written once, here.
type WorkspaceConfig struct {
	// Roots confine the file tools, and every path they touch is inside one
	// of them. Empty disables the whole set, with no file tools and no
	// checkpoint. The first is primary, and a relative path resolves against
	// it.
	//
	// Roots is a set, not one directory, because most sessions span more than
	// one repository (issue 1314). Imagine an agent with one root. It edits
	// an API and reports success. The caller it broke is in another
	// repository, and the agent cannot see that repository.
	//
	// Unset Roots deliberately does not default to the current directory.
	// files.Config.Roots explains why the tools refuse to run unconfined, and
	// the same reasoning rules out picking the confinement for a user. A model
	// can take instructions from content it read. An editor rooted somewhere
	// nobody named is then one injected instruction away from writing
	// anywhere under that directory. So enabling these tools means naming
	// directories.
	Roots []string

	// Exclude overrides the directories list_files and search_files skip.
	// Nil means files.DefaultExclude; an explicitly empty non-nil slice means
	// exclude nothing.
	Exclude []string

	// EditTools picks the editing tools offered: "edit_file", "apply_patch",
	// or both (nil). "edit_ranges" in place of "edit_file" adds ranges and
	// inserts to it. See files.Config.EditTools.
	EditTools []string

	// ReadOnly leaves only the tools that change nothing, for an agent such as
	// a reviewer. It drops the file tools that write, the shell, every command
	// without ReadOnly, formatters, checks and the git tools that write, and
	// it turns on the read-only git tools. It drops a practice that runs one
	// of the dropped commands, since the agent changed nothing to test. It
	// doesn't filter the tools of an MCP server.
	ReadOnly bool

	// CheckpointStore is where snapshots live. Empty puts them under the
	// primary root.
	//
	// It is separate from Roots. Inside a workspace, the agent could read,
	// search and edit the snapshot store, and the store grows with every
	// write. With several roots there is also no obvious one to pick. A
	// location outside all of them is cleaner, and a caller should usually
	// name one.
	CheckpointStore string

	// NoCheckpoint drops the snapshot-and-restore safety net, leaving the file
	// tools with no /undo. It is opt-out, not opt-in, because checkpoint was
	// built for write tools. Without it their effects cannot be reversed.
	NoCheckpoint bool

	// RepoMap adds a ranked repository map to the system prompt. The map's
	// symbols come from LanguageServers, so RepoMap needs them set.
	//
	// It is opt-in. Indexing takes a round trip per file, and the map adds to
	// the prompt on every turn. The map helps a model find its way around an
	// unfamiliar tree. It is wasted when the operator already knows the shape
	// of the task.
	RepoMap bool

	// LanguageServers adds LSP-in-loop. That means navigation tools, plus
	// diagnostics after every write and in each turn's context. Empty adds
	// nothing.
	//
	// It is opt-in, unlike checkpoint, because it spawns processes. A
	// checkpoint costs a directory, and any session that writes wants one. A
	// language server costs a subprocess, an index of the whole tree, and a
	// few hundred megabytes, so a caller who did not ask for one should not
	// get one. The caller also has to name the servers. Nothing here can
	// guess which languages the workspace holds, or which server the caller
	// wants for each.
	LanguageServers []lsp.ServerSpec

	// Exec adds the allowlisted command tools. Nil adds nothing.
	// WorkspaceExtensions overwrites its Roots with this config's Roots, so
	// commands run and write in the same directories as the file tools. Nil
	// Writes means the file tools that write, so Checks and Formatters run
	// after each of them.
	//
	// Checkpoint does not cover exec. It snapshots the paths named in a
	// tool's arguments, but a command can write anywhere the process can. An
	// /undo after a command restores only the file-tool edits around it. Mark
	// a command ReadOnly only when it really writes nothing.
	Exec *exec.Config

	// Plan adds update_plan, the model's published checklist (#148).
	Plan bool

	// Slots adds named state slots that the model sees on every call, so
	// they survive compaction (#279). The model writes them with write_slot.
	// With Plan on, a "plan" slot is added unless one is declared, and only
	// update_plan writes it. Empty adds none, and the plan works as before.
	Slots []agent.SlotSpec

	// Git adds ext/git. That always means read-only git tools and a per-turn
	// diff, and its fields can add commit and branch tools, worktrees and
	// review. Nil adds nothing. A workspace with no root in a git repository
	// has no git tools until the agent makes one. WorkspaceExtensions
	// overwrites its Roots with this config's Roots, and sets AllowNone.
	Git *git.Config

	// Offloading says host.Config.Offload is set, so the host stores large
	// tool results. Exec results then hold the whole capture instead of a
	// 32 KiB view, unless Exec.InlineOutput is set. A model can then find a
	// failing assertion in the middle of a long run by searching the store.
	// Set Offloading from the same config that turns offloading on, so the
	// two cannot disagree. A whole capture with no store behind it puts up to
	// 2 MiB in context. A PerTool entry that pins a run_ tool inline has the
	// same effect.
	Offloading bool

	// Instructions says how to find and load the repository's instruction
	// files, such as AGENTS.md. Nil uses agentsmd.DefaultPreset. Set it from
	// agentsmd.Preset to copy another tool's rules. The files load whenever
	// there are roots. Imagine a repository whose AGENTS.md says "never edit
	// the tests". Its authors meant that for every agent working there.
	Instructions *agentsmd.Profile

	// NoInstructions skips the instruction files altogether.
	NoInstructions bool

	// SkillDirs lists the folders to load local skills from (see
	// WorkspaceSkillDirs). Nil uses SkillsPreset's list, and an empty non-nil
	// list reads none.
	SkillDirs []string

	// SkillsPreset names the starting list when SkillDirs is nil: "chakra"
	// (the default), "codex" or "claude".
	SkillsPreset string

	// From names other coding agents whose home folders to read: "claude",
	// "codex", "copilot" or "cursor". Each adds the instructions, rules and
	// skills the user keeps there, on top of Instructions and the skill
	// folders above. chakra reads them in place, so an edit there applies
	// here too. NoInstructions leaves out the instructions and rules. It
	// doesn't read an agent's hooks, permissions or MCP servers, since those
	// run code or widen access.
	From []string

	// Practices are checks that the agent's answer has to pass, such as "the
	// tests pass" (#691). Each one runs when the main agent answers, and a
	// failing one sends it back. A Spec's Kind is CommandPasses or a key of
	// PracticeKinds. Empty adds nothing. BuildApp refuses them in a config
	// with a team, whose agents run no turn-end hooks.
	Practices []practice.Spec

	// PracticeSet adds a named list of practices under Practices: "coding"
	// wants the command called "test" to pass, and then the one called
	// "format_check" (#694). A project that has only one of the commands gets
	// only its practice. An entry of Practices with the same name replaces the
	// set's, and one with Off drops it. Empty adds none.
	PracticeSet string

	// PracticeKinds adds a program's own checks, by kind. A CommandPasses
	// entry replaces the built-in one.
	PracticeKinds practice.Kinds
}

// WorkspaceExtensions builds the file and checkpoint extensions for cfg, plus
// exec and LSP when configured.
//
// Returns nil when cfg.Roots is empty, so a caller can pass the result to
// host.WithExtension unconditionally and get today's behaviour when no
// workspace was requested. Exec or language servers without Roots is an
// error, not nil. The caller asked for them. Dropping them silently would
// leave a session without those tools, and nobody would be told.
//
// # Order matters
//
// Checkpoint comes first in the returned slice. Extensions are applied in
// registration order and their middleware keeps it, so the snapshot must be
// installed ahead of the tool that writes. Reversed, the middleware captures
// the file *after* the write and /undo restores the damage.
//
// Nothing catches that. Both orders construct, both run, and the difference
// only shows up as an /undo that appears to work and does not. So the two
// extensions are built together here. Otherwise each surface would register
// them in whatever order reads well.
//
// # Why the two are coupled
//
// Checkpoint's WriteSpec list is per tool, so with no file tools it guards
// nothing. File tools without checkpoint lose /undo, and ext/checkpoint
// exists to provide it. Wiring them separately would let a surface enable
// half of a safety property.
//
// fx.WritePaths connects them. Checkpoint and lsp need to know which file a
// call will write. The files tools resolve paths through fx.WritePaths too,
// so all three agree on that file whatever the process's working directory
// is (issue 69). Neither module imports the other.
func WorkspaceExtensions(cfg WorkspaceConfig) ([]host.Extension, error) {
	if len(cfg.Roots) == 0 {
		if cfg.Exec != nil || len(cfg.LanguageServers) > 0 {
			return nil, fmt.Errorf("workspace: exec and language servers need at least one workspace root")
		}
		if len(cfg.Practices)+len(cfg.PracticeSet) > 0 {
			return nil, fmt.Errorf("workspace: practices need at least one workspace root")
		}
		return nil, nil
	}

	if cfg.ReadOnly {
		cfg = cfg.readOnly()
	}
	var exts []host.Extension

	store := cfg.CheckpointStore
	if store == "" {
		store = cfg.Roots[0]
	}

	// Use files.New, not files.NewSource. The extension adds a prompt section
	// that describes the read-then-edit contract. With the tools alone, a
	// model discovers that contract only by failing an edit. fx is built
	// first because checkpoint and lsp resolve paths through it. The
	// registration order below does not change.
	fx, err := files.New(files.Config{Roots: cfg.Roots, Exclude: cfg.Exclude, EditTools: cfg.EditTools, ReadOnly: cfg.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("workspace files: %w", err)
	}

	if !cfg.NoCheckpoint {
		var writes []checkpoint.WriteSpec
		for _, tool := range fileWrites {
			writes = append(writes, checkpoint.WriteSpec{Tool: tool, Paths: fx.WritePaths})
		}
		cx, err := checkpoint.New(checkpoint.Config{Root: store, Writes: writes})
		if err != nil {
			return nil, fmt.Errorf("workspace checkpoint: %w", err)
		}
		exts = append(exts, cx)
	}

	if cfg.NoCheckpoint {
		exts = append(exts, fx)
	} else {
		exts = append(exts, restorable{Extension: fx})
	}

	// Built before the language servers start, so a bad command fails without
	// leaving one running. Registered after them; see below.
	var ex *exec.Extension
	var commands *exec.Source
	if cfg.Exec != nil {
		ec := *cfg.Exec
		ec.Roots = cfg.Roots
		if ec.Writes == nil {
			for _, tool := range fileWrites {
				ec.Writes = append(ec.Writes, exec.WriteSpec{Tool: tool, Paths: fx.WritePaths})
			}
		}
		if dirs := git.DataDirs(context.Background(), cfg.Roots...); len(dirs) > 0 {
			if ec.WritePaths == nil {
				ec.WritePaths = exec.DefaultWritePaths
			}
			ec.WritePaths = append(slices.Clone(ec.WritePaths), dirs...)
		}
		if cfg.Offloading && ec.InlineOutput == 0 {
			ec.InlineOutput = -1
		}
		ex, err = exec.New(ec)
		if err != nil {
			return nil, fmt.Errorf("workspace exec: %w", err)
		}
		commands = ex.Source()
	}

	if len(cfg.LanguageServers) > 0 {
		// After checkpoint, for the mirror image of checkpoint's reason.
		// Checkpoint must see a file before it is written, and this must see
		// it after. So its middleware has to sit inside checkpoint's, and
		// registration order puts it there. agentsmd registers later and adds
		// middleware inside this one, but it only reads files, so the write
		// has happened by the time this middleware's next call returns. exec
		// also registers later, and its formatters rewrite the file inside this
		// middleware, so the server checks the formatted file.
		var mapCfg *lsp.RepoMapConfig
		if cfg.RepoMap {
			mapCfg = &lsp.RepoMapConfig{}
		}
		lx, lspErr := lsp.New(lsp.Config{
			Roots:   cfg.Roots,
			RepoMap: mapCfg,
			Servers: cfg.LanguageServers,
			Writes: []lsp.WriteSpec{
				{Tool: "write_file", Paths: fx.WritePaths},
				{Tool: "edit_file", Paths: fx.WritePaths},
				{Tool: files.PatchTool, Paths: fx.WritePaths},
			},
		})
		if lspErr != nil {
			// Nothing built so far outlives this function except the
			// half-started language servers, and lsp.New has already
			// cleaned those up.
			return nil, fmt.Errorf("workspace lsp: %w", lspErr)
		}
		exts = append(exts, lx)
	}
	if ex != nil {
		exts = append(exts, ex)
	}

	switch {
	case len(cfg.Slots) > 0:
		sx, err := slotExtensions(cfg.Slots, cfg.Plan)
		if err != nil {
			return nil, fmt.Errorf("workspace slots: %w", err)
		}
		exts = append(exts, sx...)
	case cfg.Plan:
		exts = append(exts, host.NewPlanExtension())
	}

	var gx *git.Extension
	if cfg.Git != nil {
		gc := *cfg.Git
		gc.Roots = cfg.Roots
		// One config serves every workspace. A folder of notes is one too, and
		// a new project has no repository until the agent makes it.
		gc.AllowNone = true
		gx, err = git.New(gc)
		if err != nil {
			return nil, fmt.Errorf("workspace git: %w", err)
		}
		exts = append(exts, gx)
	}

	if cfg.Practices, err = cfg.practices(); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	if len(cfg.Practices) > 0 {
		px, err := newPracticesExtension(cfg, commands, gx)
		if err != nil {
			return nil, fmt.Errorf("workspace: %w", err)
		}
		exts = append(exts, px)
	}

	from, err := fromAgents(cfg.From)
	if err != nil {
		return nil, err
	}
	if !cfg.NoInstructions {
		profile := cfg.Instructions
		if profile == nil {
			p, err := agentsmd.Preset(agentsmd.DefaultPreset)
			if err != nil {
				return nil, err
			}
			profile = &p
		}
		p := *profile
		p.GlobalRules = append(slices.Clone(p.GlobalRules), from.rules...)
		ax, err := agentsmd.New(agentsmd.Config{Roots: cfg.Roots, Profile: p, Personal: from.instructions})
		if err != nil {
			return nil, fmt.Errorf("workspace instructions: %w", err)
		}
		exts = append(exts, ax)
	}

	return append(exts, host.NewFoldersExtension()), nil
}

// readOnly is c without what ReadOnly drops. It copies what it changes, since
// one config serves every session.
func (c WorkspaceConfig) readOnly() WorkspaceConfig {
	// With no writes there is nothing to restore.
	c.NoCheckpoint = true
	gc := git.Config{}
	if c.Git != nil {
		gc = *c.Git
	}
	gc.Mutations, gc.WorktreeDir = false, ""
	c.Git = &gc

	kept := map[string]bool{}
	if c.Exec != nil {
		ec := *c.Exec
		ec.Shell, ec.Checks, ec.Formatters, ec.CheckSwitch = nil, nil, nil, false
		ec.Commands = slices.DeleteFunc(slices.Clone(ec.Commands), func(s exec.CommandSpec) bool { return !s.ReadOnly })
		for _, s := range ec.Commands {
			kept[s.Name] = true
		}
		c.Exec = &ec
		if len(ec.Commands) == 0 {
			c.Exec = nil
		}
	}
	c.Practices = slices.DeleteFunc(slices.Clone(c.Practices), func(s practice.Spec) bool {
		var with struct{ Command string }
		// A With that doesn't decode has no command to keep.
		_ = json.Unmarshal(s.With.Raw(), &with)
		return s.Kind == CommandPasses && !kept[with.Command]
	})
	return c
}

// fileWrites lists the files tools that write. The checkpoint snapshots their
// writes, so restorable marks them reversible. Keeping one list means no tool
// is marked reversible without being snapshotted.
// delete_file is on it because /undo can restore a deleted file only from
// the snapshot (issue 108).
// apply_patch is on it because a patch can add, change, move and delete
// files, and the snapshot covers all of them.
var fileWrites = []string{"write_file", "edit_file", "delete_file", files.PatchTool}

// restorable wraps the files extension when a checkpoint covers its writes.
// It sets destructiveHint false on those writes, so reversible-auto runs them
// unasked. files cannot set this itself. /undo can take a write back only if
// this wiring adds a checkpoint. With --no-checkpoint the writes are not
// wrapped, and they are still destructive. A11 lets only a true inverse run
// unattended, and a checkpoint restore is one.
type restorable struct{ host.Extension }

func (r restorable) Tools() (agent.ToolSource, error) {
	src, err := r.Extension.Tools()
	if err != nil || src == nil {
		return src, err
	}
	return restorableSource{src}, nil
}

// AddRoot passes /add-dir through to the files extension. The embedded
// interface hides the method, so without this /add-dir would widen exec and
// skip files.
func (r restorable) AddRoot(dir string) error {
	if ra, ok := r.Extension.(host.RootAdder); ok {
		return ra.AddRoot(dir)
	}
	return nil
}

// RemoveRoot passes the undo through, as AddRoot does.
func (r restorable) RemoveRoot(dir string) error {
	if ra, ok := r.Extension.(host.RootAdder); ok {
		return ra.RemoveRoot(dir)
	}
	return nil
}

// SetConnections passes the connections through, as AddRoot does. Without it
// a connection's editTools would do nothing.
func (r restorable) SetConnections(conns map[string]host.ConnectionConfig, active func() string) error {
	if ct, ok := r.Extension.(host.ConnectionTools); ok {
		return ct.SetConnections(conns, active)
	}
	return nil
}

// ToolsFor passes the narrowing through. Its tools come from restorable's own
// list, so they have the destructiveHint already.
func (r restorable) ToolsFor(connection string, tools []core.ToolDef) []core.ToolDef {
	if ct, ok := r.Extension.(host.ConnectionTools); ok {
		return ct.ToolsFor(connection, tools)
	}
	return tools
}

// Reach passes the files extension's report through, as AddRoot does. Without
// it a policy never learns that read_file leaves the workspace.
func (r restorable) Reach(ctx context.Context, info agent.ToolCallInfo) []agent.Reach {
	if rr, ok := r.Extension.(host.ReachReporter); ok {
		return rr.Reach(ctx, info)
	}
	return nil
}

type restorableSource struct{ agent.ToolSource }

func (s restorableSource) Tools(ctx context.Context) ([]core.ToolDef, error) {
	defs, err := s.ToolSource.Tools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.ToolDef, len(defs))
	for i, d := range defs {
		for _, w := range fileWrites {
			if d.Name != w {
				continue
			}
			ann := make(map[string]any, len(d.Annotations)+1)
			for k, v := range d.Annotations {
				ann[k] = v
			}
			ann["destructiveHint"] = false
			d.Annotations = ann
		}
		out[i] = d
	}
	return out, nil
}

// planSlot is the slot update_plan writes when a workspace declares slots and
// none of them is named plan.
var planSlot = agent.SlotSpec{Name: "plan", MaxBytes: 4000, Description: "your plan; update_plan writes it"}

// slotExtensions serves specs, and with plan on, writes update_plan's plan
// to the plan slot. write_slot covers every other slot.
func slotExtensions(specs []agent.SlotSpec, plan bool) ([]host.Extension, error) {
	if plan && !slices.ContainsFunc(specs, func(s agent.SlotSpec) bool { return s.Name == planSlot.Name }) {
		specs = append([]agent.SlotSpec{planSlot}, specs...)
	}
	slots, err := agent.NewSlots(specs...)
	if err != nil {
		return nil, err
	}
	var writable []string
	for _, s := range slots.Specs() {
		if !plan || s.Name != planSlot.Name {
			writable = append(writable, s.Name)
		}
	}
	exts := []host.Extension{host.NewSlotsExtension(slots, writable...)}
	if plan {
		exts = append(exts, host.NewPlanSlotExtension(slots, planSlot.Name))
	}
	return exts, nil
}
