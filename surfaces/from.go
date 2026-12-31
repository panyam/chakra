package surfaces

import (
	"fmt"
	"slices"
	"sort"

	"github.com/panyam/chakra/ext/agentsmd"
)

// agentHome is what a user keeps in their home directory for one coding
// agent.
type agentHome struct {
	instructions []agentsmd.Personal
	rules        []string
	skills       []string
}

// agentHomes are the agents WorkspaceConfig.From accepts, each with the
// folders its docs give.
//
//   - codex: the docs give ~/.agents/skills. Older versions used
//     ~/.codex/skills, and people still have skills there.
//   - cursor: Cursor keeps the user's rules in its settings, not in a file.
var agentHomes = map[string]agentHome{
	"claude": {
		instructions: []agentsmd.Personal{{Paths: []string{"~/.claude/CLAUDE.md"}, Imports: true, StripComments: true}},
		rules:        []string{"~/.claude/rules"},
		skills:       []string{"~/.claude/skills"},
	},
	"codex": {
		instructions: []agentsmd.Personal{{Paths: []string{"~/.codex/AGENTS.override.md", "~/.codex/AGENTS.md"}}},
		skills:       []string{"~/.agents/skills", "~/.codex/skills"},
	},
	"copilot": {
		instructions: []agentsmd.Personal{{Paths: []string{"~/.copilot/copilot-instructions.md"}}},
		skills:       []string{"~/.copilot/skills"},
	},
	"cursor": {
		skills: []string{"~/.cursor/skills"},
	},
}

// fromAgents merges the homes of the named agents, in order.
func fromAgents(names []string) (agentHome, error) {
	var out agentHome
	for _, n := range names {
		h, ok := agentHomes[n]
		if !ok {
			known := make([]string, 0, len(agentHomes))
			for k := range agentHomes {
				known = append(known, k)
			}
			sort.Strings(known)
			return agentHome{}, fmt.Errorf("from: no agent %q (have %v)", n, known)
		}
		out.instructions = append(out.instructions, h.instructions...)
		out.rules = append(out.rules, h.rules...)
		for _, s := range h.skills {
			if !slices.Contains(out.skills, s) {
				out.skills = append(out.skills, s)
			}
		}
	}
	return out, nil
}
