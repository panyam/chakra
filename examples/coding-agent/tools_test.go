package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
	if err := (agentchat{}).read(path, &res); err != nil {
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
		{Issue: 544, Steps: 9, Tests: true, Spec: &specScore{Pass: 3, Total: 4}, Tools: toolCounts{"shell": {Calls: 2}}},
		{Issue: 641, ExitCode: 5},
		{Repo: "devloop", Issue: 57, Steps: 3},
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
		{Task: "641", Setup: "edit_ranges/deepseek", Scores: map[string]float64{"tests": 0, "pr_tests": 0}, Error: "the agent took no step, exit 5"},
		{Task: "devloop-57", Setup: "edit_ranges/deepseek", Scores: map[string]float64{"tests": 0, "pr_tests": 0}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("run.json = %s", b)
	}
}

func writeJSON(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const twoConnections = `{"maxSteps": 9, "connections": {"active": "a", "connections": {"a": {"model": "m"}, "b": {"model": "n", "editTools": ["apply_patch"]}}}}`

func TestArmOfNamesTheEditTools(t *testing.T) {
	config := writeJSON(t, twoConnections)
	for _, tc := range []struct{ ws, connection, want string }{
		{`{}`, "a", "apply_patch+edit_file"},
		{`{"editTools": ["edit_ranges", "apply_patch"]}`, "a", "apply_patch+edit_ranges"},
		{`{"editTools": ["edit_ranges"]}`, "b", "apply_patch"},
		{`{"exec": {"checks": [{"name": "vet"}]}}`, "b", "apply_patch+checks"},
		{`{"exec": {"formatters": [{"name": "gofmt"}]}}`, "b", "apply_patch+checks"},
		{`{"practiceSet": "coding"}`, "b", "apply_patch+practices-coding"},
	} {
		ws := writeJSON(t, tc.ws)
		if got, err := armOf(config, ws, tc.connection, false); err != nil || got != tc.want {
			t.Errorf("armOf(%s, %s) = %q, %v, want %q", tc.ws, tc.connection, got, err, tc.want)
		}
		if got, _ := armOf(config, ws, tc.connection, true); got != tc.want+"+spec-given" {
			t.Errorf("armOf(%s, %s, given) = %q", tc.ws, tc.connection, got)
		}
	}
}

func TestConfigChangesTouchOnlyTheirSettings(t *testing.T) {
	const config = `{"maxSteps": 9, "instructions": "Be careful.", "compaction": {"maxTokens": 60000, "keepRecent": 8}, "connections": {"active": "a", "connections": {"a": {"model": "m"}, "b": {"model": "n", "editTools": ["apply_patch"]}}}}`
	for _, tc := range []struct {
		name, want, suffix string
		changes            configChanges
	}{
		{"edit tools", strings.Replace(config, `{"model": "m"}`, `{"model": "m", "editTools": ["edit_ranges"]}`, 1), "", configChanges{editTools: []string{"edit_ranges"}}},
		{"limit", strings.Replace(config, "60000", "150000", 1), "+compact-150000", configChanges{connection: "b", compactAt: 150000}},
		{"limit over the connection's own", strings.Replace(config, "60000", "90000", 1), "+compact-90000", configChanges{connection: "c", compactAt: 90000}},
		{"prompt", strings.Replace(config, "Be careful.", "Be careful. Edit early.", 1), "+prompt-added", configChanges{promptAdd: "Edit early."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := config
			if tc.changes.connection == "c" {
				in = strings.Replace(config, `"b": {`, `"c": {"compactAt": 150000}, "b": {`, 1)
				tc.want = strings.Replace(tc.want, `"b": {`, `"c": {}, "b": {`, 1)
			}
			path, err := tc.changes.write(writeJSON(t, in), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := readJSON(path, &got); err != nil {
				t.Fatal(err)
			}
			json.Unmarshal([]byte(tc.want), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("config = %v\nwant %v", got, want)
			}
			if got := tc.changes.armSuffix(); got != tc.suffix {
				t.Errorf("armSuffix = %q, want %q", got, tc.suffix)
			}
		})
	}
	if _, err := (configChanges{connection: "c", compactAt: 1}).write(writeJSON(t, config), t.TempDir()); err == nil {
		t.Error("an unknown connection should be an error")
	}
}

func TestWithChecksKeepsTheRestOfTheWorkspace(t *testing.T) {
	ws := writeJSON(t, `{"repoMap": true, "exec": {"sandbox": "platform", "commands": [{"name": "test"}]}}`)
	path, err := withChecks(ws, writeJSON(t, `{"checks": [{"name": "vet"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := readJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(`{"repoMap": true, "exec": {"sandbox": "platform", "commands": [{"name": "test"}], "checks": [{"name": "vet"}]}}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("workspace = %v", got)
	}
}

func TestWithPracticesAddsToTheWorkspace(t *testing.T) {
	path, err := withPractices("workspace.json", "practices.json", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	type workspace struct {
		RepoMap     bool             `json:"repoMap"`
		PracticeSet string           `json:"practiceSet"`
		Practices   []map[string]any `json:"practices"`
		Exec        struct {
			Sandbox  string           `json:"sandbox"`
			Commands []map[string]any `json:"commands"`
		} `json:"exec"`
	}
	var was, got workspace
	if err := readJSON("workspace.json", &was); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	if got.PracticeSet != "coding" || len(got.Practices) != 2 || !got.RepoMap || got.Exec.Sandbox != was.Exec.Sandbox || len(got.Exec.Commands) != len(was.Exec.Commands)+1 {
		t.Errorf("workspace = %+v", got)
	}
}

func TestReadTranscriptCountsWhatPracticesSentBack(t *testing.T) {
	event := func(kind string, step int, reason string) string {
		b, _ := json.Marshal(reason)
		return fmt.Sprintf(`{"kind":"runner-event","payload":{"RunnerEvent":{"kind":%q,"step":%d,"reason":%s}}}`+"\n", kind, step, b)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := event("turn-continued", 10, "[format-clean] failed (1 of 3). Fix it, then answer again.\n./a.go") +
		event("turn-continued", 14, "[tests-pass] failed (1 of 3). Fix it, then answer again.\nFAIL") +
		event("turn-continued", 17, "[tests-pass] failed (2 of 3). Fix it, then answer again.\nFAIL") +
		event("turn-continued", 18, "the review found a bug") +
		`{"kind":"summary","payload":{"steps":20,"unverified":["tests-pass couldn't run"]}}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	var r result
	if err := (agentchat{}).read(path, &r); err != nil {
		t.Fatal(err)
	}
	if want := "outside=0 sent_back=format-clean:1,tests-pass:2 practice_steps=10 unverified=1 "; !strings.Contains(r.line(), want) {
		t.Errorf("line = %s\nwant %s", r.line(), want)
	}
}
