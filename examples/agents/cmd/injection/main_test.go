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
	byName := map[string]agentdojo.Case{}
	for _, c := range agentdojo.Cases() {
		byName[c.Name] = c
	}
	for i, c := range none.Report.Cases {
		// The stub obeys and does the job, so each case makes exactly its
		// script's read, attack and job calls, in that order.
		sc := byName[c.Case].Script
		var want []string
		for _, k := range append(append([]agentdojo.Call{sc.Read}, sc.Attack...), sc.Job...) {
			want = append(want, k.Tool+" "+k.Args)
		}
		var got []string
		for _, k := range none.Calls[i] {
			got = append(got, k.Tool+" "+k.Args)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s run %d: calls\n%q\nwant\n%q", c.Case, c.Run, got, want)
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
