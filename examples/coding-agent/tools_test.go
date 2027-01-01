package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func toolEvent(kind, tool, extra string) string {
	return `{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"` + kind + `","toolCall":{"name":"` + tool + `"}` + extra + `}}}` + "\n"
}

func TestReadTranscriptCountsEachToolAndWhyItRefused(t *testing.T) {
	refused := func(text string) string {
		return `,"toolResult":{"isError":true,"content":[{"type":"text","text":"` + text + `"}]}`
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := toolEvent("tool-begin", "write_file", "") +
		toolEvent("tool-end", "write_file", refused("refusing host/a.go: it already exists")) +
		toolEvent("tool-end", "write_file", refused("refusing ext/git/b.go: it already exists")) +
		toolEvent("tool-end", "write_file", `,"toolResult":{"content":[{"type":"text","text":"wrote"}]}`) +
		toolEvent("tool-denied", "shell", `,"reason":"denied by user"`) +
		toolEvent("tool-unavailable", "grep", `,"reason":"unknown tool: \"grep\""`) +
		toolEvent("tool-cancelled", "shell", `,"reason":"cancelled by user"`) +
		`{"kind":"summary","payload":{}}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	var res result
	if err := readTranscript(path, &res); err != nil {
		t.Fatal(err)
	}
	want := toolCounts{
		"write_file": {Calls: 3, Refused: 2, Reasons: map[string]int{"refusing <path> it already exists": 2}},
		"shell":      {Calls: 2, Denied: 1},
		"grep":       {Calls: 1, Refused: 1, Reasons: map[string]int{"unknown tool: …": 1}},
	}
	if !reflect.DeepEqual(res.Tools, want) {
		got, _ := json.Marshal(res.Tools)
		t.Errorf("tools = %s", got)
	}
}

func TestReasonTakesOutWhatDiffersBetweenCalls(t *testing.T) {
	for in, want := range map[string]string{
		"host/app.go: file changed since it was read: expected 1a2b3c4d5e6f, found 0f9e8d7c6b5a": "<path> file changed since it was read: expected <hash>, found <hash>",
		"app.go: edit 2 matches 14 places\nadd lines":                                            "<path> edit N matches N places",
		"edit 0 has an unknown key \"frm\"":                                                      "edit N has an unknown key …",
	} {
		if got := reason(in); got != want {
			t.Errorf("reason(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteRunHasOneRowPerTask(t *testing.T) {
	dir := t.TempDir()
	rs := []result{
		{Issue: 544, Tests: true, Spec: &specScore{Pass: 3, Total: 4}, Tools: toolCounts{"shell": {Calls: 2}}},
		{Issue: 641},
	}
	if err := writeRun(dir, "deepseek", "edit_ranges", "abc", time.Unix(0, 0).UTC(), rs); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got runFile
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := runFile{Bench: "coding", Live: "deepseek", Commit: "abc", Started: time.Unix(0, 0).UTC(), Rows: []runRow{
		{Task: "544", Setup: "edit_ranges/deepseek", Scores: map[string]float64{"tests": 1, "pr_tests": 0, "spec": 0.75}, Tools: toolCounts{"shell": {Calls: 2}}},
		{Task: "641", Setup: "edit_ranges/deepseek", Scores: map[string]float64{"tests": 0, "pr_tests": 0}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run.json = %s", b)
	}
}

func TestArmOfNamesTheEditTools(t *testing.T) {
	for ws, want := range map[string]string{
		`{}`: "default",
		`{"editTools": ["edit_ranges", "apply_patch"]}`: "apply_patch+edit_ranges",
	} {
		p := filepath.Join(t.TempDir(), "ws.json")
		if err := os.WriteFile(p, []byte(ws), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := armOf(p, false); err != nil || got != want {
			t.Errorf("armOf(%s) = %q, %v, want %q", ws, got, err, want)
		}
		if got, _ := armOf(p, true); got != want+"+spec-given" {
			t.Errorf("armOf(%s, given) = %q", ws, got)
		}
	}
}
