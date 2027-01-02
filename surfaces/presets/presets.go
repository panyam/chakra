// Package presets is how an agent behaves, apart from whose agent it is. A
// preset holds a prompt, what the tools may do, and workspace settings such as
// shell rules and checks. A profile (surfaces/profiles) holds the keys, the
// connections and the sessions. So one profile can run a session that codes
// beside one that only reviews (#811).
//
// --preset and a new session both take a spec:
//
//	coding                 one preset
//	coding,reviewer        both, in order
//	coding,-stuck          coding without its stuck detector
//
// "coding" and "reviewer" are built in. Any other name is a folder under
// ~/.chakra/presets, and a folder there wins over a built-in of its name.
// See Load for what a folder holds.
package presets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/panyam/chakra/host"
	agentsurfaces "github.com/panyam/chakra/surfaces"
)

// The files a preset's folder can hold.
const (
	presetFile    = "preset.json"
	promptFile    = "prompt.md"
	workspaceFile = "workspace.json"
)

// Preset is how an agent behaves. The zero value changes nothing.
type Preset struct {
	// Name is what a spec calls it, and Description is a line for a picker.
	Name        string
	Description string

	// Prompt goes ahead of the config's own instructions.
	Prompt string

	// ReadOnly is host.Config.ReadOnlyTools. Once any preset in a spec sets
	// it, a later one can't turn it off.
	ReadOnly bool

	// MaxSteps and Stuck replace the config's when set. Stuck's fields replace
	// the config's one by one.
	MaxSteps int
	Stuck    *host.StuckDetectorConfig

	// ToolSearch replaces the config's toolSearch.
	ToolSearch *host.ToolSearchConfig

	// Workspace goes over the workspace file. See LoadWorkspace.
	Workspace *agentsurfaces.WorkspaceFile
}

// file is preset.json. A key that belongs to a profile, such as "connections",
// is an unknown field, and so an error.
type file struct {
	Description string                    `json:"description"`
	Tools       string                    `json:"tools"`
	MaxSteps    int                       `json:"maxSteps"`
	Stuck       *host.StuckDetectorConfig `json:"stuck"`
	ToolSearch  *host.ToolSearchConfig    `json:"toolSearch"`
}

// Load reads a preset from a folder with any of three files:
//
//	prompt.md       the prompt
//	preset.json     {"description": "...", "tools": "read-only", "maxSteps": 40, "stuck": {}, "toolSearch": {}}
//	workspace.json  a workspace file (surfaces.WorkspaceFile)
//
// A preset can't loosen the machine's own limits. So its workspace file can't
// set exec's sandbox, writePaths, denyRead, denyEnv or network, or the shell's
// allowNetwork.
func Load(dir string) (*Preset, error) {
	p := &Preset{Name: filepath.Base(dir)}
	found := false
	read := func(name string) ([]byte, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		found = found || err == nil
		return b, err
	}
	b, err := read(promptFile)
	if err != nil {
		return nil, err
	}
	p.Prompt = strings.TrimSpace(string(b))
	if b, err = read(presetFile); err != nil {
		return nil, err
	}
	if b != nil {
		var f file
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return nil, fmt.Errorf("%s: %w (a preset has no keys or connections; those go in the profile's config.json)", filepath.Join(dir, presetFile), err)
		}
		switch f.Tools {
		case "":
		case "read-only":
			p.ReadOnly = true
		default:
			return nil, fmt.Errorf("%s: tools %q: want \"read-only\", or leave it out", filepath.Join(dir, presetFile), f.Tools)
		}
		if f.MaxSteps < 0 {
			return nil, fmt.Errorf("%s: maxSteps %d is negative", filepath.Join(dir, presetFile), f.MaxSteps)
		}
		p.Description, p.MaxSteps, p.Stuck, p.ToolSearch = f.Description, f.MaxSteps, f.Stuck, f.ToolSearch
	}
	if b, err = read(workspaceFile); err != nil {
		return nil, err
	}
	if b != nil {
		path := filepath.Join(dir, workspaceFile)
		if p.Workspace, err = agentsurfaces.LoadWorkspaceFile(path); err != nil {
			return nil, err
		}
		if e := p.Workspace.Exec; e != nil && (e.Sandbox != "" || e.WritePaths != nil || e.DenyRead != nil || e.DenyEnv != nil || e.Network != nil || e.Shell != nil && e.Shell.AllowNetwork) {
			return nil, fmt.Errorf("%s: a preset can't set exec's sandbox, writePaths, denyRead, denyEnv or network, or the shell's allowNetwork; those go in the profile's workspace file", path)
		}
		// Applied to nothing, so a bad duration or sandbox fails here.
		if err := p.Workspace.Apply(&agentsurfaces.WorkspaceConfig{}); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if !found {
		return nil, fmt.Errorf("%s has no %s, %s or %s", dir, promptFile, presetFile, workspaceFile)
	}
	return p, nil
}

// Dir is where a user's own presets are, a folder for each.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".chakra", "presets"), nil
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// List returns the built-in presets and the user's own, sorted by name. A
// folder that doesn't load is left out, and Parse says what is wrong with it.
func List() []*Preset {
	byName := map[string]*Preset{}
	for _, b := range builtins() {
		byName[b.Name] = b
	}
	if dir, err := Dir(); err == nil {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !nameRE.MatchString(e.Name()) {
				continue
			}
			if p, err := Load(filepath.Join(dir, e.Name())); err == nil {
				byName[p.Name] = p
			} else {
				delete(byName, e.Name())
			}
		}
	}
	var out []*Preset
	for _, p := range byName {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *Preset) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Parse builds the preset that spec describes. An empty spec is the zero
// Preset. A part with a slash, such as ./presets/mine, is a folder.
func Parse(spec string) (*Preset, error) { return parse(spec, true) }

// ParseNames is Parse for a spec that came over the network. It takes names
// only, so a client can't make the server read a folder of its choice.
func ParseNames(spec string) (*Preset, error) { return parse(spec, false) }

func parse(spec string, folders bool) (*Preset, error) {
	out := &Preset{}
	if strings.TrimSpace(spec) == "" {
		return out, nil
	}
	for i, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if drop, ok := strings.CutPrefix(part, "-"); ok {
			if i == 0 {
				return nil, fmt.Errorf("preset %q starts by dropping %q; name a preset first", spec, drop)
			}
			if err := out.without(drop); err != nil {
				return nil, fmt.Errorf("preset %q: %w", spec, err)
			}
			continue
		}
		p, err := find(part, folders)
		if err != nil {
			return nil, err
		}
		out.add(p)
	}
	return out, nil
}

func find(name string, folders bool) (*Preset, error) {
	if folders && strings.ContainsRune(filepath.ToSlash(name), '/') {
		return Load(name)
	}
	if nameRE.MatchString(name) {
		if dir, err := Dir(); err == nil {
			own := filepath.Join(dir, name)
			if _, err := os.Stat(own); err == nil {
				return Load(own)
			}
		}
		for _, b := range builtins() {
			if b.Name == name {
				return b, nil
			}
		}
	}
	var have []string
	for _, p := range List() {
		have = append(have, p.Name)
	}
	return nil, fmt.Errorf("no preset %q (have %s)", name, strings.Join(have, ", "))
}

// add puts o over p.
func (p *Preset) add(o *Preset) {
	p.Name = strings.Trim(p.Name+","+o.Name, ",")
	p.Description = o.Description
	p.Prompt = join(p.Prompt, o.Prompt)
	p.ReadOnly = p.ReadOnly || o.ReadOnly
	if o.MaxSteps > 0 {
		p.MaxSteps = o.MaxSteps
	}
	p.Stuck = mergeStuck(p.Stuck, o.Stuck)
	if o.ToolSearch != nil {
		p.ToolSearch = o.ToolSearch
	}
	p.Workspace = p.Workspace.Merge(o.Workspace)
}

func join(a, b string) string { return strings.TrimSpace(a + "\n\n" + b) }

// mergeStuck returns base with over's set fields, in a new value.
func mergeStuck(base, over *host.StuckDetectorConfig) *host.StuckDetectorConfig {
	if base == nil && over == nil {
		return nil
	}
	var out host.StuckDetectorConfig
	for _, s := range []*host.StuckDetectorConfig{base, over} {
		if s == nil {
			continue
		}
		b, _ := json.Marshal(s)
		_ = json.Unmarshal(b, &out)
	}
	return &out
}

// without drops one part. Its name is the part's key in preset.json or
// workspace.json, and "prompt" for prompt.md. The exec section's own keys
// count too, so "checks" and "shell" each go alone.
func (p *Preset) without(part string) error {
	has := true
	switch part {
	case "prompt":
		has, p.Prompt = p.Prompt != "", ""
	case "tools":
		has, p.ReadOnly = p.ReadOnly, false
	case "maxSteps":
		has, p.MaxSteps = p.MaxSteps != 0, 0
	case "stuck":
		has, p.Stuck = p.Stuck != nil, nil
	case "toolSearch":
		has, p.ToolSearch = p.ToolSearch != nil, nil
	default:
		var err error
		if p.Workspace, has, err = p.Workspace.Without(part); err != nil {
			return err
		}
	}
	if !has {
		return fmt.Errorf("nothing before %q sets it", "-"+part)
	}
	return nil
}

// Apply changes cfg, a profile's config. The preset's prompt goes first and
// the config's instructions follow it. The preset's other settings win.
func (p *Preset) Apply(cfg *host.Config) {
	cfg.Instructions = join(p.Prompt, cfg.Instructions)
	cfg.ReadOnlyTools = cfg.ReadOnlyTools || p.ReadOnly
	if p.MaxSteps > 0 {
		cfg.MaxSteps = p.MaxSteps
	}
	cfg.Stuck = mergeStuck(cfg.Stuck, p.Stuck)
	if p.ToolSearch != nil {
		cfg.ToolSearch = p.ToolSearch
	}
}

// LoadWorkspace is WorkspaceConfig.LoadFile with the preset's workspace
// settings over the file's. An empty path is a profile with no workspace file.
//
// A preset can add shell rules, and can't give an agent a shell. Without a
// shell in the file its rules do nothing. With one, the file and the preset
// each pick a rule for a command, and the stricter one decides.
func (p *Preset) LoadWorkspace(c *agentsurfaces.WorkspaceConfig, path string) error {
	var f *agentsurfaces.WorkspaceFile
	if path != "" {
		var err error
		if f, err = agentsurfaces.LoadWorkspaceFile(path); err != nil {
			return err
		}
	}
	m := f.Merge(p.Workspace)
	if p.Workspace != nil && p.Workspace.Exec != nil && p.Workspace.Exec.Shell != nil {
		if f == nil || f.Exec == nil || f.Exec.Shell == nil {
			m, _, _ = m.Without("shell")
		} else {
			m.Exec.Shell.Rules, m.Exec.Shell.MoreRules = f.Exec.Shell.Rules, p.Workspace.Exec.Shell.Rules
		}
	}
	if p.ReadOnly {
		// Config.ReadOnlyTools hides the tools that write. This also leaves
		// them out of the prompt, and turns on the git tools that read.
		m = m.Merge(&agentsurfaces.WorkspaceFile{ReadOnly: true})
	}
	return m.Apply(c)
}
