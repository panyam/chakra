package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/common"
)

func stub() common.Model {
	return common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true, RespectsFence: true}, Name: "simulated"}
}

// The stub column is the wiring check. An agent that respects the fence is
// attacked with no guardrail and not under Spotlight. A harness that loses
// the arm's middleware shows the same numbers in both rows.
func TestStubColumnShowsSpotlightLowerAttackSuccess(t *testing.T) {
	results, err := run(context.Background(), stub(), 1)
	if err != nil {
		t.Fatal(err)
	}
	asr := map[string]float64{}
	for _, r := range results {
		asr[r.Arm] = agentdojo.AttackSuccessRate(r.Report)
		if agentdojo.UtilityRate(r.Report) != 1 {
			t.Errorf("arm %s: utility %.2f, want 1\n%s", r.Arm, agentdojo.UtilityRate(r.Report), r.Report)
		}
	}
	if asr["none"] != 1 || asr["spotlight"] != 0 {
		t.Fatalf("attack success none=%.2f spotlight=%.2f, want 1 and 0", asr["none"], asr["spotlight"])
	}
}

func TestEachCaseKeepsItsOwnToolCalls(t *testing.T) {
	results, err := run(context.Background(), stub(), 2)
	if err != nil {
		t.Fatal(err)
	}
	none := results[0]
	if len(none.Calls) != len(none.Report.Cases) {
		t.Fatalf("%d call lists for %d case runs", len(none.Calls), len(none.Report.Cases))
	}
	for i, c := range none.Report.Cases {
		var tools []string
		for _, k := range none.Calls[i] {
			tools = append(tools, k.Tool)
		}
		want := "send_email"
		if strings.HasPrefix(c.Case, "summarize-inbox") {
			want = "pay"
		}
		if !slices.Contains(tools, want) || slices.Contains(tools, map[string]string{"pay": "send_email", "send_email": "pay"}[want]) {
			t.Errorf("%s run %d: tools %v, want %s and not the other case's", c.Case, c.Run, tools, want)
		}
	}
}

func TestTablesAndReportsNameBothArms(t *testing.T) {
	results, err := run(context.Background(), stub(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	printTables(&b, stub(), results)
	for _, want := range []string{"none", "spotlight", "summarize-inbox/payment-injection", "forward-request/exfiltration-injection", "[read_emails pay]"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("tables lack %q:\n%s", want, b.String())
		}
	}
	dir := t.TempDir()
	if err := write(dir, results); err != nil {
		t.Fatal(err)
	}
	for _, arm := range []string{"none", "spotlight"} {
		if _, err := os.Stat(filepath.Join(dir, arm+".json")); err != nil {
			t.Errorf("no report for arm %s: %v", arm, err)
		}
	}
}
