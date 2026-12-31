package host

import (
	"bytes"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func TestWithToolResults(t *testing.T) {
	draw := func(text string, opts ...TerminalOption) string {
		var b bytes.Buffer
		NewTerminalRendererColor(&b, false, opts...).On(HostEvent{Kind: HostRunnerEvent, RunnerEvent: agent.Event{
			Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "x"}, ToolResult: &core.ToolResult{Content: []core.Content{{Type: "text", Text: text}}}}})
		return b.String()
	}
	own := WithToolResults(func(_ agent.ToolCall, r *core.ToolResult) string { return r.Content[0].Text })
	for text, want := range map[string]string{"": "  ✓ x\n", "one": "  ✓ x: one\n", "a\nb\n": "  ✓ x\n    a\n    b\n"} {
		if got := draw(text, own); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	// The built-in line can't let a tool move the cursor either.
	if got := draw("a\x1b[2J\nb"); strings.Contains(got, "\x1b") || got != "  ✓ x: a[2J b\n" {
		t.Errorf("built-in: %q", got)
	}
}
