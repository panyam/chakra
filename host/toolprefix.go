package host

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// toolPrefixPattern holds the characters MCP allows in a tool name, so a
// prefixed name stays a valid one. "/" is left out, since MultiSource uses it
// in qualified names.
var toolPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// prefixSource offers a server's tools under ServerConfig.ToolPrefix (#659).
// Tools adds the prefix to each name, and Call strips it before the call
// reaches the server. It wraps outermost, after Allow and Deny, so those
// match the server's own names.
type prefixSource struct {
	inner  agent.ToolSource
	prefix string
}

func (s *prefixSource) Tools(ctx context.Context) ([]core.ToolDef, error) {
	defs, err := s.inner.Tools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]core.ToolDef, len(defs))
	for i, d := range defs {
		d.Name = s.prefix + d.Name
		out[i] = d
	}
	return out, nil
}

func (s *prefixSource) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	bare, ok := strings.CutPrefix(name, s.prefix)
	if !ok {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownTool, name)
	}
	return s.inner.Call(ctx, bare, args)
}
