package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// A model can call a tool that a Selector left out of the step, and the call
// still runs. So a gate has to read that tool's real annotations.
func TestHiddenToolKeepsItsAnnotations(t *testing.T) {
	readOnly := core.ToolDef{Name: "list_orders", Annotations: map[string]any{"readOnlyHint": true}}
	for _, hide := range []bool{false, true} {
		var got ToolCallInfo
		r, err := NewRunner(RunnerConfig{
			Provider: NewStubProvider(
				StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "list_orders", Args: core.NewRawJSON([]byte(`{}`))}}},
				StubTurn{Text: "done"},
			),
			Tools: hintSource{readOnly},
			Selector: func(_ context.Context, _ []Message, tools []core.ToolDef) ([]core.ToolDef, error) {
				if hide {
					return nil, nil
				}
				return tools, nil
			},
			ToolMiddleware: []ToolMiddleware{func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
				got = info
				return next(ctx, info)
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil); err != nil {
			t.Fatal(err)
		}
		if !got.ReadOnly || got.Destructive || !got.Idempotent {
			t.Errorf("hidden=%v: read-only=%v destructive=%v idempotent=%v, want the tool's own read-only hints", hide, got.ReadOnly, got.Destructive, got.Idempotent)
		}
	}
}

// hintSource lists the given tools and answers every call with "ok".
type hintSource []core.ToolDef

func (s hintSource) Tools(context.Context) ([]core.ToolDef, error) { return slices.Clone(s), nil }

func (s hintSource) Call(context.Context, string, map[string]any) (*core.ToolResult, error) {
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "ok"}}}, nil
}
