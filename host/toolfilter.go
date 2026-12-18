package host

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// listCheck warns once about tool names in a server's allow or deny list
// that the server doesn't offer (#545). A misspelled entry otherwise does
// nothing visible: an allow list just drops the tool, and a deny list hides
// nothing. It checks after the first listing that succeeds, since a server
// lists its tools only once it is ready.
type listCheck struct {
	inner agent.ToolSource
	field string
	names []string
	warn  func(string)
	once  sync.Once
}

// newListCheck wraps src when sc has a list to check, and returns src as is
// otherwise. "*" is not a tool name, so it is never checked.
func newListCheck(src agent.ToolSource, sc ServerConfig, warn func(string)) agent.ToolSource {
	field, names := "allow", sc.Allow
	if len(sc.Deny) > 0 {
		field, names = "deny", sc.Deny
	}
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == allowAll })
	if len(names) == 0 {
		return src
	}
	return &listCheck{inner: src, field: field, names: names, warn: func(msg string) {
		warn(fmt.Sprintf("server %s: %s", sc.ID, msg))
	}}
}

func (s *listCheck) Tools(ctx context.Context) ([]core.ToolDef, error) {
	defs, err := s.inner.Tools(ctx)
	if err != nil {
		return defs, err
	}
	s.once.Do(func() {
		offered := make(map[string]bool, len(defs))
		for _, d := range defs {
			offered[d.Name] = true
		}
		var unknown []string
		for _, n := range s.names {
			if !offered[n] {
				unknown = append(unknown, n)
			}
		}
		if len(unknown) > 0 {
			s.warn(fmt.Sprintf("%s lists %s, which the server doesn't offer", s.field, strings.Join(unknown, ", ")))
		}
	})
	return defs, nil
}

func (s *listCheck) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	return s.inner.Call(ctx, name, args)
}
