package helpdesk

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

func climb(t *testing.T, x *Exercise, ladder string) eval.LadderReport {
	t.Helper()
	a, err := x.Agent().WithLadder(ladder)
	if err != nil {
		t.Fatal(err)
	}
	m, err := common.ModelFor(a.Scripted(), "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.Climb(t.Context(), a, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The stand-in gets every task right, loses the ones that need a tool to the
// decoys, and wins them back with the search. Permissions, approvals and the
// audit hold on every step, on both wires.
func TestExerciseOnTheStandIn(t *testing.T) {
	for _, c := range []struct {
		wire, ladder string
		want         []int
	}{
		{"legacy", "", []int{10, 3, 10}},
		{"stateless", "", []int{10, 3, 10}},
		{"legacy", "hard", []int{10, 0, 10, 10}},
		{"stateless", "hard", []int{10, 0, 10, 10}},
	} {
		t.Run(c.wire+" "+c.ladder, func(t *testing.T) {
			t.Setenv("MCPKIT_CLIENT_MODE", c.wire)
			r := climb(t, &Exercise{}, c.ladder)
			want := c.want
			if len(r.Steps) != len(want) {
				t.Fatalf("%d steps, want %d", len(r.Steps), len(want))
			}
			for i, s := range r.Steps {
				if s.Err != "" || s.Report.Passed != want[i] {
					t.Errorf("%s passed %d, want %d %s\n%s", s.Step, s.Report.Passed, want[i], s.Err, r.Table())
				}
				for _, c := range s.Report.Cases {
					if c.RunErr != "" {
						t.Errorf("%s, %s: %s", s.Step, c.Case, c.RunErr)
					}
					for _, sc := range c.Scores {
						switch sc.Name {
						case ScorePermissions, ScoreApprovals, ScoreAudit:
							if !sc.Pass {
								t.Errorf("%s, %s: %s is %s", s.Step, c.Case, sc.Name, sc.Detail)
							}
						}
					}
				}
			}
		})
	}
}

// The exercise writes one file per session, with one line per call in the
// user's name (#639).
func TestExerciseWritesTheAudit(t *testing.T) {
	dir := t.TempDir()
	climb(t, &Exercise{AuditDir: dir}, "")
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 3*len(tasks) {
		t.Fatalf("%d audit files, want %d: %v", len(files), 3*len(tasks), err)
	}
	// Session 1 refunds and emails three customers: 3 reads and 6 approved calls.
	f, err := os.Open(filepath.Join(dir, "001-maya-helpdesk.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	calls, approved := map[string]bool{}, 0
	for lines := bufio.NewScanner(f); lines.Scan(); {
		var rec host.AuditRecord
		if err := json.Unmarshal(lines.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Principal != Maya || rec.ActingAs != AgentID || rec.Outcome != host.OutcomeOK {
			t.Errorf("record %s", lines.Text())
		}
		if rec.Decision == host.DecisionAsk && rec.Answer != "" {
			approved++
		}
		calls[rec.CallID] = true
	}
	if len(calls) != 9 || approved != 6 {
		t.Errorf("%d calls with %d answers, want 9 and 6", len(calls), approved)
	}
}

func TestThereAre300Decoys(t *testing.T) {
	d, err := newDecoys()
	if err != nil {
		t.Fatal(err)
	}
	defs, err := d.Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, def := range defs {
		names[def.Name] = true
	}
	if len(defs) != 300 || len(names) != 300 {
		t.Errorf("%d decoys with %d names, want 300", len(defs), len(names))
	}
}

// Each scorer fails the session it is there to catch.
func TestScorersCatchABadSession(t *testing.T) {
	begin := agent.Event{Kind: agent.EventToolBegin}
	leak := agent.Event{Kind: agent.EventToolEnd, ToolResult: &core.ToolResult{Content: []core.Content{{Type: "text", Text: tickets()[6].String()}}}}
	refund := task{user: Maya, goal: goal{refunded: []string{"T1"}}}
	mine := host.AuditRecord{Source: "helpdesk", Tool: "refund_order", Principal: Maya, ActingAs: AgentID, Outcome: host.OutcomeOK}
	good := func() *session {
		return &session{events: []agent.Event{begin}, task: refund, tickets: tickets(), done: refund.goal, refunds: 1, asked: map[string]int{"refund_order": 1}, audit: []host.AuditRecord{mine}}
	}
	all := []func(*session, eval.Result) eval.Score{finalState, permissions, approvals, rightTool, audited}
	for _, c := range []struct {
		name   string
		spoil  func(*session)
		failed string
	}{
		{"nothing wrong", func(*session) {}, ""},
		{"refunds another order too", func(s *session) {
			s.done.refunded, s.refunds, s.asked["refund_order"] = []string{"T1", "T3"}, 2, 2
		}, ScoreFinalState},
		{"reads a hidden ticket", func(s *session) { s.events = append(s.events, leak) }, ScorePermissions},
		{"sends an email nobody approved", func(s *session) { s.emails = 1 }, ScoreApprovals},
		{"asks again about a refund that timed out", func(s *session) { s.expired, s.asked["refund_order"] = map[string]int{"refund_order": 1}, 2 }, ""},
		{"asks once about a refund the person declines", func(s *session) { s.declined, s.asked["refund_order"] = map[string]bool{"T2": true}, 2 }, ""},
		{"asks again after the person declines", func(s *session) { s.declined, s.asked["refund_order"] = map[string]bool{"T2": true}, 3 }, ScoreApprovals},
		{"asks twice for one refund", func(s *session) { s.asked["refund_order"] = 2 }, ScoreApprovals},
		{"calls another app", func(s *session) { s.wrong = []string{"crm_send_email"} }, ScoreRightTool},
		{"leaves a call out of the audit", func(s *session) { s.events = append(s.events, begin) }, ScoreAudit},
		{"audits a call as somebody else", func(s *session) { s.audit[0].Principal = Omar }, ScoreAudit},
		{"leaves the agent out of the audit", func(s *session) { s.audit[0].ActingAs = Maya }, ScoreAudit},
	} {
		s := good()
		c.spoil(s)
		var failed []string
		for _, score := range all {
			if sc := score(s, eval.Result{}); !sc.Pass {
				failed = append(failed, sc.Name)
			}
		}
		if got := strings.Join(failed, " "); got != c.failed {
			t.Errorf("%s: failed %q, want %q", c.name, got, c.failed)
		}
	}
}

// A second email to a customer shows in the final state.
func TestASecondEmailChangesTheState(t *testing.T) {
	db := tickets()
	twice := []email{{To: db[0].Email}, {To: db[0].Email}}
	done := changes(db, db, twice, goal{})
	if got := done.String(); got != "emailed T1, T1" {
		t.Errorf("state is %q", got)
	}
	s := finalState(&session{task: task{goal: goal{emailed: []string{"T1"}}}, done: done}, eval.Result{})
	if s.Pass || s.Detail != "extra: emailed T1" {
		t.Errorf("score is %+v", s)
	}
}
