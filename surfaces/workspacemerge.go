package surfaces

import (
	"encoding/json"
	"fmt"
	"slices"

	agent "github.com/panyam/chakra"
)

// Merge returns f with over's settings on top, and changes neither. Either can
// be nil. A list grows by over's entries, and an entry with the same name as
// one of f's takes its place. The git, skills and instructions objects merge
// field by field. Any other field that over sets replaces f's, and a switch
// that f turned on stays on.
//
// Shell rules join too. The shell picks the longest prefix that matches, and
// the stricter of two with the same length, so over's order doesn't matter.
func (f *WorkspaceFile) Merge(over *WorkspaceFile) *WorkspaceFile {
	if over == nil {
		return f
	}
	if f == nil {
		f = &WorkspaceFile{}
	}
	out := *f
	out.Exec = f.Exec.merge(over.Exec)
	out.LanguageServers = slices.Concat(f.LanguageServers, over.LanguageServers)
	out.RepoMap = f.RepoMap || over.RepoMap
	if over.EditTools != nil {
		out.EditTools = over.EditTools
	}
	out.Instructions = mergeObjects(f.Instructions, over.Instructions)
	out.ReadOnly = f.ReadOnly || over.ReadOnly
	if over.Skills != nil {
		s := *over.Skills
		if f.Skills != nil {
			if s.Preset == "" {
				s.Preset = f.Skills.Preset
			}
			s.Dirs = slices.Concat(f.Skills.Dirs, s.Dirs)
		}
		out.Skills = &s
	}
	out.From = slices.Concat(f.From, over.From)
	out.Plan = f.Plan || over.Plan
	out.Slots = joinNamed(f.Slots, over.Slots, func(s agent.SlotSpec) string { return s.Name })
	if over.Git != nil {
		g := *over.Git
		if f.Git != nil {
			g.Mutations = g.Mutations || f.Git.Mutations
			g.Review = g.Review || f.Git.Review
			if g.WorktreeDir == "" {
				g.WorktreeDir = f.Git.WorktreeDir
			}
		}
		out.Git = &g
	}
	out.Practices = joinNamed(f.Practices, over.Practices, practiceName)
	if over.PracticeSet != "" {
		out.PracticeSet = over.PracticeSet
	}
	return &out
}

func (e *ExecFile) merge(over *ExecFile) *ExecFile {
	if over == nil {
		return e
	}
	if e == nil {
		return over
	}
	out := *e
	if over.Sandbox != "" {
		out.Sandbox = over.Sandbox
	}
	if over.Timeout != "" {
		out.Timeout = over.Timeout
	}
	if over.MaxOutput != 0 {
		out.MaxOutput = over.MaxOutput
	}
	if over.InlineOutput != 0 {
		out.InlineOutput = over.InlineOutput
	}
	if over.WritePaths != nil {
		out.WritePaths = over.WritePaths
	}
	if over.DenyRead != nil {
		out.DenyRead = over.DenyRead
	}
	if over.DenyEnv != nil {
		out.DenyEnv = over.DenyEnv
	}
	if over.Network != nil {
		out.Network = over.Network
	}
	name := func(c CheckFile) string { return c.Name }
	out.Commands = joinNamed(e.Commands, over.Commands, func(c CommandFile) string { return c.Name })
	out.Formatters = joinNamed(e.Formatters, over.Formatters, name)
	out.Checks = joinNamed(e.Checks, over.Checks, name)
	out.CheckSwitch = e.CheckSwitch || over.CheckSwitch
	switch {
	case over.Shell == nil:
	case e.Shell == nil:
		out.Shell = over.Shell
	default:
		sh := *e.Shell
		sh.Rules = slices.Concat(sh.Rules, over.Shell.Rules)
		if over.Shell.Timeout != "" {
			sh.Timeout = over.Shell.Timeout
		}
		sh.AllowNetwork = sh.AllowNetwork || over.Shell.AllowNetwork
		if over.Shell.Processes != nil {
			sh.Processes = over.Shell.Processes
		}
		out.Shell = &sh
	}
	return &out
}

// mergeObjects is the JSON object a with b's keys on top. Something that isn't
// an object can't merge. Then b is the result, and Apply says what is wrong.
func mergeObjects(a, b json.RawMessage) json.RawMessage {
	if len(a) == 0 || len(b) == 0 {
		return append(slices.Clone(a), b...)
	}
	out := map[string]json.RawMessage{}
	if json.Unmarshal(a, &out) != nil || json.Unmarshal(b, &out) != nil {
		return b
	}
	merged, err := json.Marshal(out)
	if err != nil {
		return b
	}
	return merged
}

// joinNamed is a and then b, without the entries of a that b has too.
func joinNamed[T any](a, b []T, name func(T) string) []T {
	kept := slices.DeleteFunc(slices.Clone(a), func(x T) bool {
		return slices.ContainsFunc(b, func(y T) bool { return name(y) == name(x) })
	})
	return append(kept, b...)
}

// Without returns f without one setting, and whether f had it. setting is a
// key of the file, such as "skills", or one of the exec section's lists:
// "commands", "shell", "formatters" or "checks". f can be nil, and isn't
// changed.
func (f *WorkspaceFile) Without(setting string) (*WorkspaceFile, bool, error) {
	var out WorkspaceFile
	if f != nil {
		out = *f
	}
	var exec ExecFile
	if out.Exec != nil {
		exec = *out.Exec
		out.Exec = &exec
	}
	var had bool
	switch setting {
	case "exec":
		had, out.Exec = out.Exec != nil, nil
	case "commands":
		had, exec.Commands = len(exec.Commands) > 0, nil
	case "shell":
		had, exec.Shell = exec.Shell != nil, nil
	case "formatters":
		had, exec.Formatters = len(exec.Formatters) > 0, nil
	case "checks":
		had, exec.Checks = len(exec.Checks) > 0, nil
		// set_checks needs a check to switch.
		exec.CheckSwitch = false
	case "languageServers":
		had, out.LanguageServers = len(out.LanguageServers) > 0, nil
		// The map's symbols come from the language servers.
		out.RepoMap = false
	case "repoMap":
		had, out.RepoMap = out.RepoMap, false
	case "editTools":
		had, out.EditTools = out.EditTools != nil, nil
	case "instructions":
		had, out.Instructions = out.Instructions != nil, nil
	case "skills":
		had, out.Skills = out.Skills != nil, nil
	case "from":
		had, out.From = len(out.From) > 0, nil
	case "plan":
		had, out.Plan = out.Plan, false
	case "slots":
		had, out.Slots = len(out.Slots) > 0, nil
	case "git":
		had, out.Git = out.Git != nil, nil
	case "readOnly":
		had, out.ReadOnly = out.ReadOnly, false
	case "practiceSet":
		had, out.PracticeSet = out.PracticeSet != "", ""
	case "practices":
		had = len(out.Practices)+len(out.PracticeSet) > 0
		out.Practices, out.PracticeSet = nil, ""
	default:
		return f, false, fmt.Errorf("%q is not a part of a preset", setting)
	}
	if f == nil {
		return nil, false, nil
	}
	return &out, had, nil
}
