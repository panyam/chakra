package common

import (
	"strings"
	"testing"

	"github.com/panyam/chakra/eval"
)

// A failed case with no answer shows the tool error behind it, such as a
// sub-agent's 429, rather than only "(no answer)" (#405).
func TestCaseLineShowsTheToolErrorOfAFailedCase(t *testing.T) {
	line := caseLine(eval.CaseReport{Case: "q1", ToolErr: "wiki: HTTP 429 Too Many Requests"})
	if !strings.Contains(line, "tool error  wiki: HTTP 429") {
		t.Errorf("caseLine = %q, want the tool error", line)
	}
}

// A passing case keeps its line short, even when the model recovered from a
// tool error on the way.
func TestCaseLineLeavesOutTheToolErrorOfAPassingCase(t *testing.T) {
	line := caseLine(eval.CaseReport{Case: "q1", Pass: true, Answer: "paris", ToolErr: "wiki: HTTP 429"})
	if strings.Contains(line, "tool error") {
		t.Errorf("caseLine = %q, want no tool error on a pass", line)
	}
}
