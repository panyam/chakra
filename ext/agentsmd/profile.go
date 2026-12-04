package agentsmd

import (
	"fmt"
	"sort"
)

// Walk says how far above a workspace root the startup chain looks.
type Walk string

const (
	// WalkMarker climbs to the nearest directory that holds one of
	// Profile.Markers. That directory is the project root, and the chain
	// loads from there down to the workspace root. With no marker above the
	// workspace root, only the workspace root itself is read.
	WalkMarker Walk = "marker"

	// WalkFSRoot loads from every directory above the workspace root, up to
	// but not including the filesystem root.
	WalkFSRoot Walk = "fs-root"
)

// Subdirs says whether files below a workspace root are read.
type Subdirs string

const (
	// SubdirsOff reads only the startup chain.
	SubdirsOff Subdirs = "off"

	// SubdirsLazy reads a subdirectory's file the first time a tool call
	// names a path in that subdirectory, and shows it to the model from the
	// next model call on.
	SubdirsLazy Subdirs = "lazy"
)

// Changes says what happens when a loaded file changes during a session.
type Changes string

const (
	// ChangesFreeze reads each file once. Later edits apply from the next
	// session.
	ChangesFreeze Changes = "freeze"

	// ChangesNotice checks every directory read so far before each model
	// call. A file that changed, appeared or was deleted is shown to the
	// model with a note saying which version it replaces.
	ChangesNotice Changes = "notice"
)

// Profile is one tool's rules for finding and loading instruction files.
// Preset returns the named ones. New takes each zero field in a profile as
// written, so start from a preset and change what differs.
type Profile struct {
	// Names are tried in order in each directory, and the first one present
	// and non-empty is read. A name may include a directory
	// (".claude/CLAUDE.md").
	Names []string `json:"names,omitempty"`

	// Override, when present in a directory, is read instead of Names.
	Override string `json:"override,omitempty"`

	// Local is a personal, usually uncommitted file read after the
	// directory's main file.
	Local string `json:"local,omitempty"`

	// Fallback names are read only when no directory in the startup chain
	// has a Names, Override or Local file. A lazily read subdirectory uses
	// them when it has none of its own. Claude Code treats AGENTS.md beside
	// CLAUDE.md the same way.
	Fallback []string `json:"fallback,omitempty"`

	// GlobalDir holds the user's own file, read before everything else with
	// the same Names and Override rules. A leading "~" is the home
	// directory. Empty reads none.
	GlobalDir string `json:"globalDir,omitempty"`

	// Walk and Markers decide where the startup chain begins. Markers
	// default to [".git"] under WalkMarker.
	Walk    Walk     `json:"walk,omitempty"`
	Markers []string `json:"markers,omitempty"`

	// PrimaryOnly reads the startup chain for the first workspace root only,
	// as a tool with one working directory does.
	PrimaryOnly bool `json:"primaryOnly,omitempty"`

	Subdirs Subdirs `json:"subdirs,omitempty"`
	Changes Changes `json:"changes,omitempty"`

	// Imports expands "@path" references the way Claude Code does. A path is
	// relative to the file that holds it. References inside code spans and
	// fenced blocks are ignored, and imports go at most four hops deep. A
	// project file may import only from inside the workspace roots, and the
	// global file may import from anywhere.
	Imports bool `json:"imports,omitempty"`

	// StripComments drops block-level HTML comments outside code blocks, so
	// notes for human maintainers cost no context.
	StripComments bool `json:"stripComments,omitempty"`

	// Rules are rule folders or single rule files, relative to each workspace
	// root, such as ".cursor/rules" or ".claude/rules". A folder is read
	// recursively for .md and .mdc files. Each rule's frontmatter says when
	// it applies: always, once a tool call names a path matching its globs,
	// or, from its description alone, when the model judges it relevant (see
	// rules.go). Under ChangesFreeze rules are read once, when the first
	// turn starts. Under ChangesNotice an edited, added or deleted rule is
	// shown to the model before the next model call. A user can also apply
	// a rule by writing @name in a message, where name is the rule's file
	// name without its extension.
	Rules []string `json:"rules,omitempty"`

	// GlobalRules are the user's own rule folders, read before Rules. A
	// leading "~" is the home directory. A glob in one of these rules
	// matches paths relative to whichever workspace root holds them.
	GlobalRules []string `json:"globalRules,omitempty"`

	// NestedRules are rule folders read inside each subdirectory the agent
	// touches, such as Cursor's .cursor/rules. Their globs are relative to
	// that subdirectory, and an always rule there applies within it. They
	// need Subdirs set to SubdirsLazy, since that is what notices a touched
	// subdirectory.
	NestedRules []string `json:"nestedRules,omitempty"`

	// MaxBytes caps the text of every file loaded, together. A file that
	// crosses the cap is cut, and later ones are named as skipped. Zero or
	// less means no cap.
	MaxBytes int `json:"maxBytes,omitempty"`
}

// DefaultPreset is the profile WorkspaceExtensions uses when none is named.
const DefaultPreset = "chakra"

// presets are profiles that copy how other coding agents load their
// instruction files, plus chakra's own default. Preset hands out copies, so
// no importer can change one for the whole process (#315).
//
//   - codex follows the Codex CLI: ~/.codex first, then one file per
//     directory from the git root down to the working directory,
//     AGENTS.override.md over AGENTS.md, skipping empty files, 32 KiB
//     combined, read once per run.
//   - claude follows Claude Code: ~/.claude/CLAUDE.md, then CLAUDE.md and
//     CLAUDE.local.md in every directory above the working directory,
//     AGENTS.md only when there is no CLAUDE.md, subdirectory files once the
//     agent touches a file there, @path imports and stripped HTML comments,
//     no size cap, and the rules in .claude/rules and ~/.claude/rules. Claude Code re-reads its
//     files after a compaction. This preset reads them once, so the two
//     match until a session compacts.
//   - cursor follows Cursor: AGENTS.md from the git root down, nested
//     AGENTS.md once the agent touches a directory, then the legacy
//     .cursorrules file and the rules in .cursor/rules, read once,
//     including a .cursor/rules folder in any subdirectory the agent
//     touches. Cursor's user rules live in its settings rather than in
//     files, so they aren't read.
//   - chakra is Codex's file rules with lazy subdirectories and change
//     notices, over every workspace root.
var presets = map[string]Profile{
	"codex": {
		Names:       []string{"AGENTS.md"},
		Override:    "AGENTS.override.md",
		GlobalDir:   "~/.codex",
		Walk:        WalkMarker,
		Markers:     []string{".git"},
		PrimaryOnly: true,
		Subdirs:     SubdirsOff,
		Changes:     ChangesFreeze,
		MaxBytes:    32 << 10,
	},
	"claude": {
		Names:         []string{"CLAUDE.md", ".claude/CLAUDE.md"},
		Local:         "CLAUDE.local.md",
		Fallback:      []string{"AGENTS.md", ".claude/AGENTS.md"},
		GlobalDir:     "~/.claude",
		Walk:          WalkFSRoot,
		PrimaryOnly:   true,
		Subdirs:       SubdirsLazy,
		Changes:       ChangesFreeze,
		Imports:       true,
		StripComments: true,
		Rules:         []string{".claude/rules"},
		GlobalRules:   []string{"~/.claude/rules"},
	},
	"cursor": {
		Names:       []string{"AGENTS.md"},
		Walk:        WalkMarker,
		Markers:     []string{".git"},
		PrimaryOnly: true,
		Subdirs:     SubdirsLazy,
		Changes:     ChangesFreeze,
		Rules:       []string{".cursorrules", ".cursor/rules"},
		NestedRules: []string{".cursor/rules"},
	},
	"chakra": {
		Names:    []string{"AGENTS.md", "CLAUDE.md"},
		Override: "AGENTS.override.md",
		Walk:     WalkMarker,
		Markers:  []string{".git"},
		Subdirs:  SubdirsLazy,
		Changes:  ChangesNotice,
		MaxBytes: 32 << 10,
	},
}

// Preset returns a copy of the named preset, so a caller can change its
// fields without touching the preset itself.
func Preset(name string) (Profile, error) {
	p, ok := presets[name]
	if !ok {
		names := make([]string, 0, len(presets))
		for n := range presets {
			names = append(names, n)
		}
		sort.Strings(names)
		return Profile{}, fmt.Errorf("agentsmd: no preset %q (have %v)", name, names)
	}
	p.Names = append([]string(nil), p.Names...)
	p.Fallback = append([]string(nil), p.Fallback...)
	p.Markers = append([]string(nil), p.Markers...)
	p.Rules = append([]string(nil), p.Rules...)
	p.GlobalRules = append([]string(nil), p.GlobalRules...)
	p.NestedRules = append([]string(nil), p.NestedRules...)
	return p, nil
}

func (p Profile) validate() error {
	if len(p.NestedRules) > 0 && p.Subdirs != SubdirsLazy {
		return fmt.Errorf("agentsmd: nestedRules needs subdirs %q, which notices the subdirectories they are read in", SubdirsLazy)
	}
	if len(p.Names) == 0 && p.Override == "" && p.Local == "" && len(p.Fallback) == 0 && !p.hasRules() {
		return fmt.Errorf("agentsmd: profile names no files")
	}
	switch p.Walk {
	case WalkMarker, WalkFSRoot:
	default:
		return fmt.Errorf("agentsmd: walk %q, want %q or %q", p.Walk, WalkMarker, WalkFSRoot)
	}
	switch p.Subdirs {
	case SubdirsOff, SubdirsLazy:
	default:
		return fmt.Errorf("agentsmd: subdirs %q, want %q or %q", p.Subdirs, SubdirsOff, SubdirsLazy)
	}
	switch p.Changes {
	case ChangesFreeze, ChangesNotice:
	default:
		return fmt.Errorf("agentsmd: changes %q, want %q or %q", p.Changes, ChangesFreeze, ChangesNotice)
	}
	return nil
}

// hasRules reports whether the profile reads any rule folder.
func (p Profile) hasRules() bool {
	return len(p.Rules) > 0 || len(p.GlobalRules) > 0 || len(p.NestedRules) > 0
}
