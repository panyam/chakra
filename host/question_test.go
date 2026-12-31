package host

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func TestPlainQuestionTakesOutTheFences(t *testing.T) {
	q := "Change 1:\n" + FenceDiff("  - a\n  + b\n") + "\nChange 2:\n" + FenceDiff("  + c")
	if got, want := PlainQuestion(q), "Change 1:\n  - a\n  + b\n\nChange 2:\n  + c\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, same := range []string{"Run it?", "```\ncode\n```", "```diff\n  - never closed"} {
		if got := PlainQuestion(same); got != same {
			t.Errorf("PlainQuestion(%q) = %q", same, got)
		}
	}
}

func TestTerminalPromptHidesTheFences(t *testing.T) {
	var out bytes.Buffer
	ui := terminalElicitationUI(bufio.NewReader(strings.NewReader("n\n")), &out)
	_, _ = ui(context.Background(), core.ElicitationRequest{Message: "Apply?\n" + FenceDiff("  + b")})
	if s := out.String(); !strings.Contains(s, "  + b") || strings.Contains(s, "```") {
		t.Errorf("prompt = %q", s)
	}
}
