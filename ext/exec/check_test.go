package exec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
