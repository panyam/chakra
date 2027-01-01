package exec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// checkSource has one check, "lint", that fails while any .go file in the
// root says "broken", and runs after write_file on .go files.
func checkSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := workspace(t)
	src := mustSource(t, Config{
		Roots:   []string{root},
		Sandbox: Unconfined(),
		Checks: []CheckSpec{{
			Name:       "lint",
			Argv:       []string{"sh", "-c", `if grep -l broken *.go; then exit 1; fi`},
			Extensions: []string{".go"},
		}},
		Writes: []WriteSpec{{Tool: "write_file", Paths: func(args map[string]any) []string {
			p, _ := args["path"].(string)
			return []string{filepath.Join(root, p)}
		}}},
	})
	return src, root
}

// write calls the middleware for a write_file call, with next writing the
// file and returning result.
func write(t *testing.T, src *Source, root, name, path, text string, result *core.ToolResult) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"path": path})
	info := agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: name, Args: core.NewRawJSON(raw)}}
	res, err := src.CheckAfterWrite()(context.Background(), info, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
		if !result.IsError {
			if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return result, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func wrote() *core.ToolResult {
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "wrote it"}}}
}

func TestACheckRunsAfterAWriteAndJoinsItsResult(t *testing.T) {
	src, root := checkSource(t)
	got := write(t, src, root, "write_file", "a.go", "package a // broken", wrote())
	if !strings.HasPrefix(got, "wrote it\n") || !strings.Contains(got, "Check lint (sh -c") || !strings.Contains(got, "fails after this edit, exit 1. New since the last check:\na.go") {
		t.Errorf("a breaking write:\n%s", got)
	}
	got = write(t, src, root, "write_file", "a.go", "package a", wrote())
	if !strings.Contains(got, "Check lint (") || !strings.Contains(got, ") passes after this edit.") {
		t.Errorf("a fixing write:\n%s", got)
	}
}

func TestACheckSkipsFailedWritesOtherFilesAndOtherTools(t *testing.T) {
	src, root := checkSource(t)
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused := &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: "refused"}}}
	for _, c := range []struct {
		tool, path string
		res        *core.ToolResult
	}{
		{"write_file", "b.go", refused},
		{"write_file", "notes.md", wrote()},
		{"read_file", "a.go", wrote()},
	} {
		if got := write(t, src, root, c.tool, c.path, "x", c.res); strings.Contains(got, "Check lint") {
			t.Errorf("%s %s ran the check:\n%s", c.tool, c.path, got)
		}
	}
}

func TestChecksAloneMakeASourceWithNoTools(t *testing.T) {
	src, _ := checkSource(t)
	defs, err := src.Tools(context.Background())
	if err != nil || len(defs) != 0 {
		t.Errorf("tools = %v, %v; want none", defs, err)
	}
	if mustSource(t, baseConfig(t, echoSpec())).CheckAfterWrite() != nil {
		t.Errorf("a source with no checks has check middleware")
	}
}

func TestChecksNeedWrites(t *testing.T) {
	cfg := Config{Roots: []string{workspace(t)}, Sandbox: Unconfined(), Checks: []CheckSpec{{Name: "lint", Argv: []string{"true"}}}}
	if _, err := NewSource(cfg); err == nil || !strings.Contains(err.Error(), "Config.Writes") {
		t.Errorf("checks with no writes: err = %v, want one naming Config.Writes", err)
	}
	cfg.Writes = []WriteSpec{{Tool: "write_file", Paths: func(map[string]any) []string { return nil }}}
	cfg.Checks = append(cfg.Checks, cfg.Checks[0])
	if _, err := NewSource(cfg); err == nil || !strings.Contains(err.Error(), "two checks") {
		t.Errorf("two checks with one name: err = %v", err)
	}
}

// A problem the repo had before the write isn't reported again, and only
// the one the write added is.
func TestACheckReportsOnlyWhatTheWriteAdded(t *testing.T) {
	src, root := checkSource(t)
	if err := os.WriteFile(filepath.Join(root, "old.go"), []byte("package a // broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := write(t, src, root, "write_file", "a.go", "package a", wrote())
	if !strings.Contains(got, "still fails, exit 1, and this edit added nothing to it. Lines it reported before that still stand: 1.") {
		t.Errorf("a write that adds nothing:\n%s", got)
	}
	got = write(t, src, root, "write_file", "a.go", "package a // broken", wrote())
	if !strings.Contains(got, "New since the last check:\na.go\nLines it reported before that still stand: 1.") || strings.Contains(got, "old.go") {
		t.Errorf("a write that adds one:\n%s", got)
	}
}

// {dir} and {file} name the written file, relative to the check's
// directory, and the check runs once per different expansion.
func TestACheckNamesTheWrittenFile(t *testing.T) {
	root := workspace(t)
	if err := os.MkdirAll(filepath.Join(root, "money"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "money/b.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := mustSource(t, Config{
		Roots:   []string{root},
		Sandbox: Unconfined(),
		Checks:  []CheckSpec{{Name: "where", Argv: []string{"sh", "-c", `echo "$0 $1"; exit 1`, "{dir}", "{file}"}}},
		Writes: []WriteSpec{{Tool: "write_file", Paths: func(map[string]any) []string {
			return []string{filepath.Join(root, "money/a.go"), filepath.Join(root, "money/b.go"), "/elsewhere/c.go"}
		}}},
	})
	got := write(t, src, root, "write_file", "money/a.go", "x", wrote())
	for _, want := range []string{"./money ./money/a.go", "./money ./money/b.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("no run for %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "elsewhere") {
		t.Errorf("a path outside the root ran the check:\n%s", got)
	}
	if _, err := NewSource(Config{Roots: []string{root}, Sandbox: Unconfined(), Writes: []WriteSpec{{Tool: "w", Paths: func(map[string]any) []string { return nil }}}, Checks: []CheckSpec{{Name: "bad", Argv: []string{"{file}"}}}}); err == nil {
		t.Errorf("a placeholder in Argv[0] was accepted")
	}
}

// An old warning that an edit moved down two lines still counts as old.
func TestAMovedProblemIsNotNew(t *testing.T) {
	before := checkRun{exit: 1, lines: []string{"cart/cart.go:23:8: too many return values"}}
	after := checkRun{exit: 1, lines: []string{"cart/cart.go:25:8: too many return values", "report/report.go:16:9: not enough return values"}}
	got := renderCheck("vet", "go vet ./...", after, before, true)
	if !strings.Contains(got, "New since the last check:\nreport/report.go:16:9") || strings.Contains(got, "cart.go") {
		t.Errorf("render:\n%s", got)
	}
}

// countingSource has one check that appends a line to runs.log in its root
// each time it runs, so a test can count the runs.
func countingSource(t *testing.T, extra func(*Config)) (*Source, string) {
	t.Helper()
	root := workspace(t)
	cfg := Config{
		Roots:   []string{root},
		Sandbox: Unconfined(),
		Checks: []CheckSpec{{
			Name:       "lint",
			Argv:       []string{"sh", "-c", `echo run >> runs.log; if grep -l broken *.go; then exit 1; fi`},
			Extensions: []string{".go"},
		}},
		Writes: []WriteSpec{{Tool: "write_file", Paths: func(args map[string]any) []string {
			p, _ := args["path"].(string)
			return []string{filepath.Join(root, p)}
		}}},
	}
	if extra != nil {
		extra(&cfg)
	}
	return mustSource(t, cfg), root
}

func runs(t *testing.T, root string) int {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(root, "runs.log"))
	return strings.Count(string(b), "run")
}

func writeCall(id, path string) agent.ToolCall {
	raw, _ := json.Marshal(map[string]any{"path": path})
	return agent.ToolCall{ID: id, Name: "write_file", Args: core.NewRawJSON(raw)}
}

// stepWrite runs the middleware for one of a step's writes.
func stepWrite(t *testing.T, src *Source, root string, step int, call agent.ToolCall, siblings []agent.ToolCall, text string) string {
	info := agent.ToolCallInfo{Step: step, Call: call, StepCalls: siblings}
	res, err := src.CheckAfterWrite()(context.Background(), info, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
		var a map[string]any
		_ = call.Args.Bind(&a)
		if err := os.WriteFile(filepath.Join(root, a["path"].(string)), []byte(text), 0o644); err != nil {
			return nil, err
		}
		return wrote(), nil
	})
	if err != nil {
		t.Error(err)
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func TestAStepsWritesRunTheChecksOnce(t *testing.T) {
	src, root := countingSource(t, nil)
	calls := []agent.ToolCall{writeCall("w1", "a.go"), writeCall("w2", "b.go"), writeCall("w3", "c.go")}
	out := make([]string, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text := "package x"
			if i == 1 {
				text = "package x // broken"
			}
			out[i] = stepWrite(t, src, root, 1, c, calls, text)
		}()
	}
	wg.Wait()
	// One run before the step's writes, for the baseline, and one after.
	if n := runs(t, root); n != 2 {
		t.Errorf("the check ran %d times for three writes, want 2", n)
	}
	var reports, pointers int
	for _, o := range out {
		if strings.Contains(o, "Check lint (") {
			reports++
			if !strings.Contains(o, "b.go") {
				t.Errorf("the report misses the broken file:\n%s", o)
			}
		}
		if strings.Contains(o, "run once for this step's 3 writes") {
			pointers++
		}
	}
	if reports != 1 || pointers != 2 {
		t.Errorf("%d results carry the report and %d point to it, want 1 and 2:\n%s", reports, pointers, strings.Join(out, "\n---\n"))
	}
}

// A sibling that never reaches the check, say one an earlier middleware
// refused, doesn't keep the step's report from the model.
func TestALateSiblingDoesNotHoldTheReport(t *testing.T) {
	old := checkGrace
	checkGrace = 50 * time.Millisecond
	defer func() { checkGrace = old }()
	src, root := countingSource(t, nil)
	calls := []agent.ToolCall{writeCall("w1", "a.go"), writeCall("w2", "b.go")}
	got := stepWrite(t, src, root, 1, calls[0], calls, "package x // broken")
	if !strings.Contains(got, "Check lint (") || !strings.Contains(got, "a.go") {
		t.Errorf("a write whose sibling never came should carry the report:\n%s", got)
	}
	if n := len(src.checkGroups.groups); n != 0 {
		t.Errorf("%d groups left in the map after the grace ran out, want 0", n)
	}
}

func TestTheModelSwitchesACheckOffAndOn(t *testing.T) {
	src, root := countingSource(t, func(c *Config) { c.CheckSwitch = true })
	defs, _ := src.Tools(context.Background())
	if len(defs) != 1 || defs[0].Name != SetChecksTool || !strings.Contains(defs[0].Description, "lint (sh -c") {
		t.Fatalf("tools = %+v, want set_checks naming lint", defs)
	}
	res, err := src.Call(context.Background(), SetChecksTool, map[string]any{"off": []any{"lint"}})
	if err != nil || res.IsError || res.Content[0].Text != "On: none. Off: lint." {
		t.Fatalf("switching lint off = %+v, %v", res, err)
	}
	if got := write(t, src, root, "write_file", "a.go", "package a // broken", wrote()); strings.Contains(got, "Check lint") || runs(t, root) != 0 {
		t.Errorf("lint is off but ran:\n%s", got)
	}
	src.Call(context.Background(), SetChecksTool, map[string]any{"on": []any{"lint"}})
	if got := write(t, src, root, "write_file", "a.go", "package a // broken", wrote()); !strings.Contains(got, "Check lint") {
		t.Errorf("lint is back on but didn't run:\n%s", got)
	}
	if res, _ := src.Call(context.Background(), SetChecksTool, map[string]any{"off": []any{"rm"}}); !res.IsError {
		t.Error("switching an unknown check should be refused")
	}
}

func TestCheckSwitchNeedsChecks(t *testing.T) {
	_, err := NewSource(Config{Roots: []string{workspace(t)}, Sandbox: Unconfined(), Commands: []CommandSpec{{Name: "ls", Argv: []string{"ls"}, Description: "list files"}}, CheckSwitch: true})
	if err == nil || !strings.Contains(err.Error(), "CheckSwitch needs Config.Checks") {
		t.Errorf("err = %v", err)
	}
}

// formatSource has one formatter, "fmt", run through sh: it rewrites a .go
// file whose text says "messy", and fails on one that says "bad".
func formatSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := workspace(t)
	return mustSource(t, Config{
		Roots:   []string{root},
		Sandbox: Unconfined(),
		Formatters: []CheckSpec{{
			Name:       "fmt",
			Argv:       []string{"sh", "-c", `if grep -q bad "$1"; then echo "syntax error" >&2; exit 2; fi; if grep -q messy "$1"; then echo "package a // tidy" > "$1"; fi`, "fmt", "{file}"},
			Extensions: []string{".go"},
		}},
		Writes: []WriteSpec{{Tool: "write_file", Paths: func(args map[string]any) []string {
			p, _ := args["path"].(string)
			return []string{filepath.Join(root, p)}
		}}},
	}), root
}

func TestAFormatterThatRewritesAFileSaysToReadItAgain(t *testing.T) {
	src, root := formatSource(t)
	got := write(t, src, root, "write_file", "a.go", "package a // messy", wrote())
	if !strings.Contains(got, "Formatter fmt (") || !strings.Contains(got, "rewrote") || !strings.Contains(got, "Read it again before you edit it.") {
		t.Errorf("a rewritten file:\n%s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.go")); !strings.Contains(string(b), "tidy") {
		t.Errorf("the formatter didn't run: %q", b)
	}
	if got := write(t, src, root, "write_file", "a.go", "package a", wrote()); strings.Contains(got, "Formatter") {
		t.Errorf("a file the formatter left alone shouldn't mention it:\n%s", got)
	}
	if got := write(t, src, root, "write_file", "a.go", "package a // bad", wrote()); !strings.Contains(got, "failed, exit 2:\nsyntax error") {
		t.Errorf("a failing formatter should report its output:\n%s", got)
	}
}

func TestAFormatterSkipsAFailedWrite(t *testing.T) {
	src, root := formatSource(t)
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a // messy"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused := &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: "refused"}}}
	if got := write(t, src, root, "write_file", "a.go", "x", refused); strings.Contains(got, "Formatter") {
		t.Errorf("a refused write ran the formatter:\n%s", got)
	}
}

// goneSource has one formatter and two checks that fail on a missing target,
// as gofmt and go vet do. The write tool "move" writes both of its paths, as
// apply_patch does when a patch moves a file.
func goneSource(t *testing.T) (*Source, string) {
	t.Helper()
	root := workspace(t)
	goFiles := []string{".go"}
	return mustSource(t, Config{
		Roots:      []string{root},
		Sandbox:    Unconfined(),
		Formatters: []CheckSpec{{Name: "fmt", Argv: []string{"ls", "{file}"}, Extensions: goFiles}},
		Checks: []CheckSpec{
			{Name: "file", Argv: []string{"ls", "{file}"}, Extensions: goFiles},
			{Name: "dir", Argv: []string{"sh", "-c", `ls "$0"/*.go`, "{dir}"}, Extensions: goFiles},
		},
		Writes: []WriteSpec{{Tool: "move", Paths: func(args map[string]any) []string {
			var out []string
			for _, k := range []string{"from", "to"} {
				if p, _ := args[k].(string); p != "" {
					out = append(out, filepath.Join(root, p))
				}
			}
			return out
		}}},
	}), root
}

// move moves from to to through the middleware, or deletes it when to is "".
func move(t *testing.T, src *Source, root, from, to string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"from": from, "to": to})
	info := agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: "move", Args: core.NewRawJSON(raw)}}
	res, err := src.CheckAfterWrite()(context.Background(), info, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
		if to == "" {
			return wrote(), os.Remove(filepath.Join(root, from))
		}
		return wrote(), os.Rename(filepath.Join(root, from), filepath.Join(root, to))
	})
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func TestADeletedOrMovedFileIsNotAFailure(t *testing.T) {
	src, root := goneSource(t)
	for _, p := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(root, p), []byte("package a"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := move(t, src, root, "a.go", "c.go")
	for _, want := range []string{"Check file (ls ./c.go) passes", "Check dir ("} {
		if !strings.Contains(got, want) {
			t.Errorf("a move: no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "fail") || strings.Contains(got, "./a.go") {
		t.Errorf("a move reported the old name:\n%s", got)
	}

	got = move(t, src, root, "b.go", "")
	if strings.Contains(got, "fail") || !strings.Contains(got, "Check dir (") {
		t.Errorf("a delete that leaves c.go should only check the directory:\n%s", got)
	}

	got = move(t, src, root, "c.go", "")
	if want := "wrote it\nNo check ran, since this edit left no file for one to check."; got != want {
		t.Errorf("deleting the last file:\n%s\nwant\n%s", got, want)
	}
}

// A check with no placeholder still runs after a delete, since removing a
// file can break the files that use it.
func TestADeleteRunsAWholeProjectCheck(t *testing.T) {
	src, root := goneSource(t)
	src.checks[0].cmd.spec.Argv = []string{"sh", "-c", "echo undefined: Gone; exit 1"}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := move(t, src, root, "a.go", ""); !strings.Contains(got, "Check file (sh -c echo undefined: Gone; exit 1)") {
		t.Errorf("the whole-project check didn't run:\n%s", got)
	}
}

// The roots are resolved through symlinks, and a write tool may name a file
// the way the user named the workspace.
func TestACheckFindsAFileUnderALinkedRoot(t *testing.T) {
	link := filepath.Join(workspace(t), "link")
	if err := os.Symlink(workspace(t), link); err != nil {
		t.Fatal(err)
	}
	src := mustSource(t, Config{
		Roots:   []string{link},
		Sandbox: Unconfined(),
		Checks:  []CheckSpec{{Name: "where", Argv: []string{"echo", "{dir}", "{file}"}}},
		Writes: []WriteSpec{{Tool: "write_file", Paths: func(args map[string]any) []string {
			return []string{filepath.Join(link, args["path"].(string))}
		}}},
	})
	if got := write(t, src, link, "write_file", "a.go", "x", wrote()); !strings.Contains(got, "Check where (echo ./. ./a.go) passes") {
		t.Errorf("a file under a linked root:\n%s", got)
	}
}
