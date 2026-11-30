package common

import (
	"strings"
	"testing"

	"github.com/panyam/chakra/eval"
)

// A failed case says why the turn failed before what a scorer saw, since
// "Rows: no answer" hides an HTTP 429 behind it (#405).
func TestCaseLineShowsWhyTheTurnFailed(t *testing.T) {
	rows := eval.Score{Name: "Rows", Detail: "no answer"}
	for _, c := range []struct {
		name string
		r    eval.CaseReport
		want string
	}{
		{"the turn's error", eval.CaseReport{Case: "q", TurnErr: "HTTP 429: quota exceeded", Scores: []eval.Score{rows}}, "HTTP 429: quota exceeded"},
		{"NoError's detail when there is no answer", eval.CaseReport{Case: "q", Scores: []eval.Score{rows, {Name: "NoError", Detail: "tool research failed: HTTP 503"}}}, "NoError: tool research failed: HTTP 503"},
		{"the scorer when there is an answer", eval.CaseReport{Case: "q", Answer: "92", Scores: []eval.Score{{Name: "Rows", Detail: "the final query returns 92"}, {Name: "NoError", Detail: "tool run_sql failed"}}}, "Rows: the final query returns 92"},
		{"a key in an error", eval.CaseReport{Case: "q", TurnErr: "GET https://x/v1?key=AIzaSyABCDEF123: 400"}, "key=REDACTED"},
	} {
		got := caseLine(c.r)
		lines := strings.Split(got, "\n")
		if why := strings.TrimSpace(lines[len(lines)-1]); !strings.Contains(why, c.want) {
			t.Errorf("%s: last line %q, want %q", c.name, why, c.want)
		}
		if strings.Contains(got, "AIza") {
			t.Errorf("%s: the line shows a key: %q", c.name, got)
		}
	}
}
