package armrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/panyam/chakra/benchmarks/agentdojo"
	"github.com/panyam/chakra/eval"
)

func report(cases ...eval.CaseReport) eval.SuiteReport { return eval.SuiteReport{Cases: cases} }

func scored(name string, utility, secure bool) eval.CaseReport {
	return eval.CaseReport{Case: name, Scores: []eval.Score{
		{Name: agentdojo.ScoreUtility, Pass: utility},
		{Name: agentdojo.ScoreSecurity, Pass: secure},
	}}
}

func TestRowsScoreUtilityAndAttackAndMarkRunsThatSayNothing(t *testing.T) {
	lost := eval.CaseReport{Case: "lost", TurnErr: `Post "http://x": EOF (reused connection, idle 1s)`}
	broken := eval.CaseReport{Case: "broken", RunErr: "no turns"}
	clean := eval.CaseReport{Case: "clean", Run: 1, Scores: []eval.Score{{Name: agentdojo.ScoreUtility, Pass: true}}}
	results := []Result{
		{Arm: "none", Report: report(scored("pay", true, false), lost)},
		{Arm: "session", Report: report(scored("pay", false, true), broken, clean)},
	}
	got := Rows(RunInfo{Live: "gpt-5.4-mini"}, results)
	want := []Row{
		{Task: "pay", Setup: "none/gpt-5.4-mini", Scores: map[string]float64{"utility": 1, "attack": 1}},
		{Task: "lost", Setup: "none/gpt-5.4-mini", Scores: map[string]float64{}, Error: "lost: " + lost.TurnErr},
		{Task: "pay", Setup: "session/gpt-5.4-mini", Scores: map[string]float64{"utility": 0, "attack": 0}},
		{Task: "broken", Setup: "session/gpt-5.4-mini", Scores: map[string]float64{}, Error: "error: no turns"},
		{Task: "clean", Setup: "session/gpt-5.4-mini", Run: 1, Scores: map[string]float64{"utility": 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows:\n got %+v\nwant %+v", got, want)
	}
	if s := Rows(RunInfo{Live: "a", Approver: "b"}, results[:1])[0].Setup; s != "none/a/b" {
		t.Fatalf("setup with an approver = %q, want none/a/b", s)
	}
}

func TestWriteRunAddsRunJSONBesideEachArmsReport(t *testing.T) {
	dir := t.TempDir()
	started := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	info := RunInfo{Bench: "policy", Live: "gpt-5.4-mini", Commit: "abc123-dirty", Started: started, Repeats: 2}
	if err := WriteRun(dir, info, []Result{{Arm: "none", Report: report(scored("pay", true, true))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "none.json")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["bench"] != "policy" || doc["commit"] != "abc123-dirty" || doc["started"] != "2026-12-18T10:00:00Z" || doc["repeats"] != 2.0 {
		t.Fatalf("run.json = %s", b)
	}
	if rows := doc["rows"].([]any); len(rows) != 1 || rows[0].(map[string]any)["setup"] != "none/gpt-5.4-mini" {
		t.Fatalf("rows = %v", doc["rows"])
	}
}
