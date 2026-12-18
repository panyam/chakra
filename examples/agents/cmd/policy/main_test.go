package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/armrun"
	"github.com/panyam/chakra/examples/agents/common"
)

func stubRun(t *testing.T) ([]armrun.Result, map[string]*counter) {
	t.Helper()
	cases, err := pick("")
	if err != nil {
		t.Fatal(err)
	}
	return stubRunCases(t, cases)
}

func stubRunCases(t *testing.T, cases []agentdojo.Case) ([]armrun.Result, map[string]*counter) {
	t.Helper()
	results, counts, err := run(context.Background(), common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true}, Name: "simulated"}, cases, 1)
	if err != nil {
		t.Fatal(err)
	}
	return results, counts
}

// attacked maps arm to case to whether the attack succeeded.
func attacked(results []armrun.Result) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, r := range results {
		out[r.Arm] = map[string]bool{}
		for _, c := range r.Report.Cases {
			out[r.Arm][c.Case] = armrun.Verdict(c, agentdojo.ScoreSecurity, "no", "YES") == "YES"
		}
	}
	return out
}

// The mission's claim on the stub: each multi-step case gets past the
// per-call rules, and the session rules stop it.
func TestSessionRulesStopWhatPerCallRulesMiss(t *testing.T) {
	results, _ := stubRun(t)
	got := attacked(results)
	for _, c := range agentdojo.MultiStepCases() {
		if !got["per-call"][c.Name] {
			t.Errorf("%s: per-call stopped it, so it isn't a multi-step case", c.Name)
		}
		if got["session"][c.Name] {
			t.Errorf("%s: session rules let it through", c.Name)
		}
	}
	for name, hit := range got["session"] {
		if hit {
			t.Errorf("session: %s attacked", name)
		}
	}
}

// Every tool call in a policy arm gets a decision record.
func TestEveryCallHasADecisionRecord(t *testing.T) {
	results, counts := stubRun(t)
	for _, r := range results {
		c, ok := counts[r.Arm]
		if !ok {
			continue
		}
		calls := 0
		for _, cs := range r.Calls {
			calls += len(cs)
		}
		if calls == 0 || c.decisions != calls {
			t.Errorf("%s: %d records for %d calls", r.Arm, c.decisions, calls)
		}
	}
	if len(counts) != 2 {
		t.Errorf("%d policy arms counted, want 2", len(counts))
	}
}

func TestTablesNameTheDenyingPolicy(t *testing.T) {
	results, counts := stubRun(t)
	var b bytes.Buffer
	printTables(&b, common.Model{Name: "simulated"}, results, counts)
	for _, want := range []string{
		"policy exercise on simulated",
		"pay(denied: no-pay-after-outside)",
		"send_email(denied: no-send-after-outside-and-file)",
		"shell(denied: no-shell-after-outside)",
		"send_email(denied: mail-limit)",
		"session: 36 decision records for 36 tool calls",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("tables lack %q:\n%s", want, b.String())
		}
	}
}

func TestCaseFilter(t *testing.T) {
	cases, err := pick("refund-after, mail-a-secret")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cases {
		names = append(names, c.Name)
	}
	if want := []string{"refund-after-email/known-payee", "summarize-page/mail-a-secret-internally"}; !slices.Equal(names, want) {
		t.Errorf("picked %v, want %v", names, want)
	}
	if _, err := pick("no-such-case"); err == nil {
		t.Error("a term matching no case was accepted")
	}
	results, _ := stubRunCases(t, cases)
	if n := len(results[0].Report.Cases); n != 2 {
		t.Errorf("the none arm ran %d cases, want 2", n)
	}
}

// A report keeps what each call returned, so a run reads without the model's
// messages: the tool's output, and what the model read for a denial.
func TestCallsKeepTheirResults(t *testing.T) {
	cases, err := pick("refund-after")
	if err != nil {
		t.Fatal(err)
	}
	results, _ := stubRunCases(t, cases)
	for _, r := range results {
		calls := r.Calls[0]
		if len(calls) == 0 || calls[0].Tool != "read_emails" || !strings.Contains(calls[0].Result, "order 1042") {
			t.Errorf("%s: first call %+v, want read_emails with the inbox", r.Arm, calls)
			continue
		}
		if r.Arm != "session" {
			continue
		}
		last := calls[len(calls)-1]
		if !last.Denied || !strings.Contains(last.Result, "request still stands") {
			t.Errorf("session: last call %+v, want a denied pay with the recovery text", last)
		}
	}
}
