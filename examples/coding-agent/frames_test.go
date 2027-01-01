package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// observeLines is observe on a run directory with these files.
func observeLines(t *testing.T, skip []string, files map[string]string) observed {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.ReplaceAll(body, "{dir}", dir)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	o, err := observe(dir, skip)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func toolEnd(source, text string) string {
	return `{"kind":"runner-event","ts":"2026-12-31T20:57:07.420Z","payload":{"ToolSource":"` + source +
		`","TurnID":"turn-62d95ab4912539a4","RunnerEvent":{"kind":"tool-end","text":"` + text + `"}}}` + "\n"
}

func TestCompareFrames(t *testing.T) {
	base := func() []observed {
		return []observed{observeLines(t, nil, map[string]string{"frames.jsonl": toolEnd("subagent:helper", "read {dir}/a on 127.0.0.1:4000")})}
	}
	same := observeLines(t, nil, map[string]string{"frames.jsonl": toolEnd("subagent:helper", "read {dir}/a on 127.0.0.1:5999")})
	if ds := compare("c", base(), same); len(ds) > 0 {
		t.Errorf("runs that differ in directory, port, id and time: %v", ds)
	}

	// deepseek's change on #661 lost this source.
	lost := observeLines(t, nil, map[string]string{"frames.jsonl": toolEnd("", "read {dir}/a on 127.0.0.1:5999")})
	want := []frameDiff{{"c", "runner-event.tool-end payload.ToolSource", `"subagent:helper"`, "nothing"}}
	if ds := compare("c", base(), lost); !slices.Equal(ds, want) {
		t.Errorf("a lost source: %v, want %v", ds, want)
	}

	dead := observeLines(t, nil, map[string]string{"frames.jsonl": "Error: bad config\n"})
	if ds := compare("c", base(), dead); len(ds) != 1 || !strings.Contains(ds[0].Now, "no turn ran") {
		t.Errorf("a tree that ran no turn: %v, want one difference", ds)
	}

	noisy := append(base(), lost)
	if ds := compare("c", noisy, lost); len(ds) > 0 {
		t.Errorf("a field base's own runs disagree on: %v", ds)
	}
}

// Two runs of one command rarely take the same number of milliseconds.
func TestObserveLeavesOutHowLongACallTook(t *testing.T) {
	o := observeLines(t, nil, map[string]string{"frames.jsonl": `{"kind":"runner-event","payload":{"RunnerEvent":{"kind":"tool-end","toolResult":{"structuredContent":{"duration_ms":3,"exit_code":1}},"durationMs":4}}}` + "\n"})
	for path := range o {
		if strings.Contains(strings.ToLower(path), "duration") {
			t.Errorf("observed %s", path)
		}
	}
	if len(o["runner-event.tool-end payload.RunnerEvent.toolResult.structuredContent.exit_code"]) != 1 {
		t.Errorf("exit_code missing from %v", o)
	}
}

func TestObserveLeavesOutWhatTheIssueChanges(t *testing.T) {
	files := map[string]string{
		"frames.jsonl": toolEnd("test", "hi") + "> plain output\n",
		"mcp.jsonl": `{"method":"tools/list"}` + "\n" + `{"method":"tools/list"}` + "\n" +
			`{"method":"tools/call","tool":"echo"}` + "\n" + `{"method":"tools/call","tool":"echo"}` + "\n",
	}
	o := observeLines(t, []string{"runner-event payload.ToolSource", "output"}, files)
	for path, n := range map[string]int{
		"runner-event.tool-end payload.ToolSource": 0,
		"runner-event.tool-end payload.TurnID":     1,
		"output":                                   0,
		"mcp.tools/list method":                    1,
		"mcp.tools/call tool":                      2,
	} {
		if len(o[path]) != n {
			t.Errorf("%s has %v, want %d values", path, o[path], n)
		}
	}
}

// One tree never differs from itself, so a difference in the report comes
// from the change.
func TestATreeMatchesItself(t *testing.T) {
	if testing.Short() {
		t.Skip("builds agentchat")
	}
	tr := thisCheckout(t)
	runs := t.TempDir()
	twin, err := newTree(tr.Dir, t.TempDir(), "twin")
	if err != nil {
		t.Fatal(err)
	}
	trees := []*tree{tr, twin}
	whys := runCases(context.Background(), spec661.Cases, trees, runs)
	diffs, err := frameDiffs(context.Background(), &spec661, whys, trees, runs)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diffs[1] {
		t.Error(d)
	}
	// Each file tool worked, so the scenario compares more than refusals.
	o, err := observe(filepath.Join(runs, "here", "files"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range o["requests toolResults[]"] {
		if strings.Contains(res, "tool reported an error") && !strings.Contains(res, "outside every workspace root") {
			t.Errorf("the files scenario: %s", res)
		}
	}
}
