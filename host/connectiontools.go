package host

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// ConnectionTools is an optional interface an Extension implements when the
// tools it offers depend on the model. Imagine a session on two connections.
// One model writes patches well, and the other does better with exact
// replacements. The files extension gives each its own edit tool (#769).
//
// The extension's Tools lists every tool any connection may be offered, so
// each call finds its source, and approval and policy see the same definitions
// as for any other tool. Before each model call the host passes that list to
// ToolsFor with the connection that answers the call. So /provider and step
// routes both reach it. Sub-agents don't go through ToolsFor.
//
// The host uses neither method in an App with no connections.
type ConnectionTools interface {
	// SetConnections is called once, while the host applies extensions and
	// before it lists any tool. conns is every configured connection, and
	// active returns the name of the current one. PromptSections run once per
	// turn and can read active. An error fails NewApp, so a bad setting on a
	// connection shows at startup. Don't change conns.
	SetConnections(conns map[string]ConnectionConfig, active func() string) error

	// ToolsFor returns what the named connection is offered, from this
	// extension's own tools. It may drop a tool, or change its description
	// and schema. It may not add or rename one, since the host routes calls by
	// the names Tools listed. It must return a new slice and leave tools and
	// its maps as they are. A tool an earlier stage took away isn't in tools.
	ToolsFor(connection string, tools []core.ToolDef) []core.ToolDef
}

// connectionTools are the extensions that implement ConnectionTools.
type connectionTools struct {
	source string
	ext    ConnectionTools
}

// setConnections registers ext under its source id when it implements
// ConnectionTools.
func (a *App) setConnections(name string, ext Extension) error {
	ct, ok := ext.(ConnectionTools)
	if !ok || a.connections == nil {
		return nil
	}
	if err := ct.SetConnections(a.connections.conns, a.connections.Active); err != nil {
		return fmt.Errorf("host: extension %q: %w", name, err)
	}
	a.connectionTools = append(a.connectionTools, connectionTools{source: name, ext: ct})
	return nil
}

// toolsFor narrows tools to what connection is offered. A name that is no
// connection, such as a custom router's label, gets the active connection's
// tools. A ConnectionTools answer can bring back a tool that ReadOnlyTools
// took out, so that filter runs last.
func (a *App) toolsFor(ctx context.Context, connection string, tools []core.ToolDef) ([]core.ToolDef, error) {
	if len(a.connectionTools) == 0 {
		return a.offered(tools), nil
	}
	if _, ok := a.connections.conns[connection]; !ok {
		connection = a.connections.Active()
	}
	for _, ct := range a.connectionTools {
		own, _, err := a.sources.SourceTools(ctx, ct.source)
		if err != nil {
			return nil, fmt.Errorf("host: extension %q tools: %w", ct.source, err)
		}
		tools = narrow(ct, connection, own, tools)
	}
	return a.offered(tools), nil
}

// offered is tools without the ones that Config.ReadOnlyTools hides.
func (a *App) offered(tools []core.ToolDef) []core.ToolDef {
	if !a.cfg.ReadOnlyTools {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), func(d core.ToolDef) bool { return !offeredReadOnly(d) })
}

// narrow puts ct's answer in place of its own tools, and leaves every other
// source's where they are. own is what ct's source lists. Two sources with one
// tool name list it as "source/name". The extension knows only its bare names,
// so the prefix comes off for ToolsFor and goes back on after.
func narrow(ct connectionTools, connection string, own, tools []core.ToolDef) []core.ToolDef {
	names := map[string]bool{}
	for _, d := range own {
		names[d.Name] = true
	}
	bare := func(d core.ToolDef) string { return strings.TrimPrefix(d.Name, ct.source+"/") }
	var offered []core.ToolDef
	for _, d := range tools {
		if names[bare(d)] {
			d.Name = bare(d)
			offered = append(offered, d)
		}
	}
	if len(offered) == 0 {
		return tools
	}
	keep := map[string]core.ToolDef{}
	for _, d := range ct.ext.ToolsFor(connection, offered) {
		keep[d.Name] = d
	}
	out := make([]core.ToolDef, 0, len(tools))
	for _, d := range tools {
		if !names[bare(d)] {
			out = append(out, d)
		} else if k, ok := keep[bare(d)]; ok {
			k.Name = d.Name
			out = append(out, k)
		}
	}
	return out
}

// connectionToolsStage narrows the tools before each model call. It goes
// after the stage that routes the call, since it reads which connection
// answers.
func (a *App) connectionToolsStage() agent.StepStage {
	return agent.StepStage{
		Name:  "host.connection_tools",
		Scope: agent.ScopeRequest,
		Run: func(ctx context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			tools, err := a.toolsFor(ctx, v.ProviderName, v.Tools)
			if err != nil {
				return v, err
			}
			v.Tools = tools
			return v, nil
		},
	}
}
