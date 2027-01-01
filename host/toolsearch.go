package host

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// ToolSearchConfig lets the main agent search for a server's tools instead of
// reading all of them on every model call (#638). See agent.ToolSearch.
//
// It covers the tools of Config.Servers and of WithToolSource. The host's own
// tools and an extension's are always offered, since other parts of the host
// tell the model to call them.
type ToolSearchConfig struct {
	// Pinned lists tools that are offered without a search, by the name the
	// model sees. A name ending in "*" pins every tool that starts with the
	// rest of it, such as "helpdesk_*".
	Pinned []string `json:"pinned,omitempty"`

	// Limit is how many tools one search loads. Zero means 5.
	Limit int `json:"limit,omitempty"`
}

// validate checks c against the rest of cfg.
func (c *ToolSearchConfig) validate(cfg *Config) error {
	if c.Limit < 0 {
		return fmt.Errorf("toolSearch.limit is %d, want 0 or more", c.Limit)
	}
	if slices.Contains(c.Pinned, "") {
		return errors.New("toolSearch.pinned has an empty name")
	}
	if cfg.Team != nil {
		return errors.New("toolSearch covers the main agent, and a team replaces it, so set one or the other")
	}
	return nil
}

func (c *ToolSearchConfig) pins(name string) bool {
	return slices.ContainsFunc(c.Pinned, func(p string) bool {
		prefix, wild := strings.CutSuffix(p, "*")
		return name == p || wild && strings.HasPrefix(name, prefix)
	})
}

// sourceToolSearch is the source id of search_tools.
const sourceToolSearch = "tool-search"

// buildToolSearch adds search_tools to the main agent's tools.
func (a *App) buildToolSearch(c *ToolSearchConfig) (*agent.ToolSearch, error) {
	ts, err := agent.NewToolSearch(agent.ToolSearchConfig{
		Tools:  a.sources,
		Limit:  c.Limit,
		Pinned: func(d core.ToolDef) bool { return c.pins(d.Name) || !a.searchable(d.Name) },
	})
	if err != nil {
		return nil, err
	}
	if err := a.sources.Add(sourceToolSearch, ts); err != nil {
		return nil, fmt.Errorf("host: tool search: %w", err)
	}
	return ts, nil
}

// searchable reports whether name is a server's tool or a WithToolSource
// source's.
func (a *App) searchable(name string) bool {
	// Offloading adds this tool around the aggregate, and ownerOf lists every
	// server again for a name it doesn't know.
	if name == agent.ReadToolResultName {
		return false
	}
	id, ok := a.ownerOf(agent.ToolCall{Name: name})
	return ok && a.searchableSources[id]
}
