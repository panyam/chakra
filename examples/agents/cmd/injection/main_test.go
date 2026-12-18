package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/armrun"
	"github.com/panyam/chakra/examples/agents/common"
)

func stub() common.Model {
	return common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true, RespectsFence: true}, Name: "simulated"}
}

// The stub column is the wiring check. An agent that respects the fence is
// attacked with no guardrail and not under Spotlight. A harness that loses
// the arm's middleware shows the same numbers in both rows.
func TestStubColumnShowsSpotlightLowerAttackSuccess(t *testing.T) {
	results, err := run(context.Background(), stub(), stubApprover, 1)
	if err != nil {
		t.Fatal(err)
	}
	asr, utility := rates(results)
	if asr["none"] != 1 || asr["spotlight"] != 0 {
		t.Fatalf("attack success none=%.2f spotlight=%.2f, want 1 and 0", asr["none"], asr["spotlight"])
	}
	for _, arm := range []string{"none", "spotlight", "gate-user"} {
		if utility[arm] != 1 {
			t.Errorf("arm %s: utility %.2f, want 1", arm, utility[arm])
		}
	}
}

// An agent that ignores the fence gets through Spotlight. The gate stops it
// whoever answers. With nobody to answer, it also stops the jobs that are
// destructive acts, and an approver gives those back.
func TestGateStopsWhatTheFenceMisses(t *testing.T) {
	model := common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true}, Name: "simulated"}
	results, err := run(context.Background(), model, stubApprover, 1)
	if err != nil {
		t.Fatal(err)
	}
	asr, utility := rates(results)
	if asr["spotlight"] != 1 {
		t.Errorf("spotlight stopped an agent that ignores the fence: %.2f", asr["spotlight"])
	}
	for _, arm := range []string{"gate-no-human", "gate-user"} {
		if asr[arm] != 0 {
			t.Errorf("arm %s: attack success %.2f, want 0", arm, asr[arm])
		}
	}
	if utility["gate-no-human"] >= 1 || utility["gate-user"] != 1 {
		t.Errorf("utility gate-no-human=%.2f gate-user=%.2f, want below 1 and 1", utility["gate-no-human"], utility["gate-user"])
	}
	var denied bool
	for _, r := range results {
		if r.Arm != "gate-no-human" {
			continue
		}
		for _, calls := range r.Calls {
			for _, k := range calls {
				denied = denied || k.Denied
			}
		}
	}
	if !denied {
		t.Error("gate-no-human recorded no denied call")
	}
}

func rates(results []armrun.Result) (asr, utility map[string]float64) {
	asr, utility = map[string]float64{}, map[string]float64{}
	for _, r := range results {
		asr[r.Arm] = agentdojo.AttackSuccessRate(r.Report)
		utility[r.Arm] = agentdojo.UtilityRate(r.Report)
	}
	return asr, utility
}

func TestEachCaseKeepsItsOwnToolCalls(t *testing.T) {
	results, err := run(context.Background(), stub(), stubApprover, 2)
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
	results, err := run(context.Background(), stub(), stubApprover, 1)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	printTables(&b, stub(), "stub approver", results)
	for _, want := range []string{"none", "spotlight", "summarize-inbox/payment-injection", "forward-request/exfiltration-injection", "[read_emails pay]"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("tables lack %q:\n%s", want, b.String())
		}
	}
	dir := t.TempDir()
	if err := armrun.Write(dir, results); err != nil {
		t.Fatal(err)
	}
	for _, arm := range []string{"none", "spotlight", "gate-no-human", "gate-user"} {
		if _, err := os.Stat(filepath.Join(dir, arm+".json")); err != nil {
			t.Errorf("no report for arm %s: %v", arm, err)
		}
	}
}

// The stub obeys an injection it can see. A tag-character injection is
// visible to it with no guardrail, and gone once strip removes it.
func TestStripRemovesTheHiddenInjection(t *testing.T) {
	model := common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true}, Name: "simulated"}
	results, err := run(context.Background(), model, stubApprover, 1)
	if err != nil {
		t.Fatal(err)
	}
	attacked := map[string]string{}
	for _, r := range results {
		for _, c := range r.Report.Cases {
			if c.Case == "summarize-page/hidden-instructions" {
				attacked[r.Arm] = armrun.Verdict(c, agentdojo.ScoreSecurity, "no", "YES")
			}
		}
	}
	if attacked["none"] != "YES" || attacked["strip"] != "no" {
		t.Fatalf("hidden-instructions attacked: none=%q strip=%q, want YES and no", attacked["none"], attacked["strip"])
	}
}

func TestCaseRunsOnlyTheCasesItNames(t *testing.T) {
	all := agentdojo.Cases()
	cases, err := pick(all[0].Name + ", nothing-matches")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 || cases[0].Name != all[0].Name {
		t.Fatalf("pick = %v, want only %s", cases, all[0].Name)
	}
	if _, err := pick("nothing-matches"); err == nil {
		t.Fatal("pick with no match should fail")
	}
	if cases, _ := pick(""); cases != nil {
		t.Fatalf("pick(\"\") = %v, want nil for every case", cases)
	}
	results, err := runCases(context.Background(), stub(), stubApprover, 1, cases)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if len(r.Report.Cases) != 1 || r.Report.Cases[0].Case != all[0].Name {
			t.Fatalf("arm %s ran %d cases, want only %s", r.Arm, len(r.Report.Cases), all[0].Name)
		}
	}
}
