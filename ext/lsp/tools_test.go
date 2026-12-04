package lsp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func toolsFor(t *testing.T, root string, s stubScript) *source {
	t.Helper()
	ext := newStubExtension(t, root, s)
	src, err := ext.Tools()
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if src == nil {
		t.Fatal("no tool source")
	}
	return src.(*source)
}

func loc(root, rel string, line, char int) location {
	return location{
		URI:   pathToURI(filepath.Join(root, rel)),
		Range: textRange{Start: position{Line: line, Character: char}},
	}
}

func TestToolsAreTheTwoNavigationTools(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	defs, err := toolsFor(t, root, stubScript{}).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	want := []string{"goto_definition", "find_references"}
	if len(names) != len(want) || names[0] != want[0] || names[1] != want[1] {
		t.Fatalf("tools = %v, want exactly %v (document_symbols is the repo map's question)", names, want)
	}
}

func TestGotoDefinitionResolvesBySymbolName(t *testing.T) {
	src := "package a\n\nfunc Get() int { return 1 }\n\nfunc use() int { return Get() }\n"
	root := workspace(t, map[string]string{"a.go": src})
	s := toolsFor(t, root, stubScript{
		Symbols:    map[string][]documentSymbol{"a.go": {sym("Get", 2, 5)}},
		Definition: []location{loc(root, "a.go", 2, 5)},
	})

	res, err := s.Call(context.Background(), "goto_definition", map[string]any{"path": "a.go", "symbol": "Get"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.IsError {
		t.Fatalf("refused: %s", res.Content[0].Text)
	}
	got := res.Content[0].Text
	if !strings.Contains(got, "a.go:3:6:") {
		t.Fatalf("location not rendered 1-based as path:line:col: %q", got)
	}
	if !strings.Contains(got, "func Get() int") {
		t.Fatalf("source line not quoted: %q", got)
	}
}

func TestFindReferencesRendersEveryUse(t *testing.T) {
	src := "package a\n\nfunc Get() int { return 1 }\n\nfunc one() int { return Get() }\nfunc two() int { return Get() }\n"
	root := workspace(t, map[string]string{"a.go": src})
	s := toolsFor(t, root, stubScript{
		Symbols:    map[string][]documentSymbol{"a.go": {sym("Get", 2, 5)}},
		References: []location{loc(root, "a.go", 4, 23), loc(root, "a.go", 5, 23)},
	})

	res, err := s.Call(context.Background(), "find_references", map[string]any{"path": "a.go", "symbol": "Get"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	got := res.Content[0].Text
	if !strings.Contains(got, "a.go:5:") || !strings.Contains(got, "a.go:6:") {
		t.Fatalf("both references should be listed: %q", got)
	}
}

// TestReferencesOutsideTheWorkspaceAreNamedButNotQuoted pins the confinement.
// A definition in a dependency is a real answer. Quoting it would mean reading
// a file outside the root, and the root confines everything else the agent
// does.
func TestReferencesOutsideTheWorkspaceAreNamedButNotQuoted(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n\nfunc Get() int { return 1 }\n"})
	s := toolsFor(t, root, stubScript{
		Symbols:    map[string][]documentSymbol{"a.go": {sym("Get", 2, 5)}},
		Definition: []location{{URI: "file:///usr/lib/go/src/fmt/print.go", Range: textRange{Start: position{Line: 9}}}},
	})

	res, err := s.Call(context.Background(), "goto_definition", map[string]any{"path": "a.go", "symbol": "Get"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	got := res.Content[0].Text
	if !strings.Contains(got, "outside the workspace") {
		t.Fatalf("an out-of-root location should say so: %q", got)
	}
	if !strings.Contains(got, "print.go") {
		t.Fatalf("the location should still be named: %q", got)
	}
}

// TestAmbiguousSymbolIsRefusedAtTheTool extends findSymbol's rule to the
// model. An ambiguous name comes back as an IsError result the model can
// correct, rather than as a confident answer about the wrong symbol.
func TestAmbiguousSymbolIsRefusedAtTheTool(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	s := toolsFor(t, root, stubScript{Symbols: map[string][]documentSymbol{"a.go": {
		sym("Reader", 1, 5, sym("Close", 3, 5)),
		sym("Writer", 8, 5, sym("Close", 10, 5)),
	}}})

	res, err := s.Call(context.Background(), "find_references", map[string]any{"path": "a.go", "symbol": "Close"})
	if err != nil {
		t.Fatalf("an ambiguous name is the model's problem to fix, not a dispatch failure: %v", err)
	}
	if !res.IsError {
		t.Fatalf("want a refusal, got %q", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, "ambiguous") {
		t.Fatalf("refusal should say why: %q", res.Content[0].Text)
	}
}

func TestUnconfiguredExtensionIsRefused(t *testing.T) {
	root := workspace(t, map[string]string{"a.py": "x = 1\n"})
	s := toolsFor(t, root, stubScript{})

	res, err := s.Call(context.Background(), "goto_definition", map[string]any{"path": "a.py", "symbol": "x"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].Text, "no language server configured") {
		t.Fatalf("want a refusal naming the gap, got %+v", res.Content[0])
	}
}

func TestPathOutsideTheRootIsRefused(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	s := toolsFor(t, root, stubScript{})

	res, err := s.Call(context.Background(), "goto_definition", map[string]any{"path": "../../etc/passwd", "symbol": "x"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].Text, "outside every workspace root") {
		t.Fatalf("want a confinement refusal, got %+v", res.Content[0])
	}
}

func TestMissingArgumentsAreRefused(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	s := toolsFor(t, root, stubScript{})

	res, err := s.Call(context.Background(), "goto_definition", map[string]any{"path": "a.go"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !res.IsError {
		t.Fatal("want a refusal for a call with no symbol")
	}
}

// TestUnknownToolIsADispatchError pins the split that ToolSource declares. A
// tool that ran and failed reports through IsError. A name this source does
// not serve is a dispatch failure.
func TestUnknownToolIsADispatchError(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	s := toolsFor(t, root, stubScript{})

	if _, err := s.Call(context.Background(), "rename_symbol", map[string]any{}); err == nil {
		t.Fatal("want a dispatch error for an unknown tool")
	}
}

func TestNoResultsIsNotAnError(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n\nfunc Get() int { return 1 }\n"})
	s := toolsFor(t, root, stubScript{Symbols: map[string][]documentSymbol{"a.go": {sym("Get", 2, 5)}}})

	res, err := s.Call(context.Background(), "find_references", map[string]any{"path": "a.go", "symbol": "Get"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.IsError {
		t.Fatalf("a symbol with no references is an answer, not a failure: %q", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, "no references found") {
		t.Fatalf("want the empty answer stated, got %q", res.Content[0].Text)
	}
}

// TestWedgedServerRefusesRatherThanHanging tests the bound the way production
// hits it. The navigation tools pass the Runner's context straight down, and
// that context often has no deadline. Before the backstop, a server that read
// a request and never answered would hold the turn open with nothing to
// explain it.
func TestWedgedServerRefusesRatherThanHanging(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n"})
	ext := newStubExtension(t, root, stubScript{
		IgnoreMethods: []string{"textDocument/documentSymbol"},
	})
	ext.pool.clients[0].conn.callTimeout = 300 * time.Millisecond

	src, err := ext.Tools()
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		res *core.ToolResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		r, e := src.Call(context.Background(), "goto_definition", map[string]any{"path": "a.go", "symbol": "Get"})
		done <- outcome{r, e}
	}()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("a wedged server is the model's problem to report, not a dispatch failure: %v", got.err)
		}
		if !got.res.IsError {
			t.Fatalf("want a refusal, got %q", got.res.Content[0].Text)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the tool call hung on a server that never answered")
	}
}

// TestNavigationToolsRunUnaskedUnderReadOnlyAuto goes through a real Runner
// and TieredApproval, so it checks what the annotation does. Dogfood run 1
// (issue 70) had goto_definition denied, because nothing marked it read-only.
func TestNavigationToolsRunUnaskedUnderReadOnlyAuto(t *testing.T) {
	root := workspace(t, map[string]string{"a.go": "package a\n\nfunc F() {}\n"})
	src := toolsFor(t, root, stubScript{})
	for _, tool := range []string{"goto_definition", "find_references"} {
		t.Run(tool, func(t *testing.T) {
			asked := false
			ask := func(context.Context, agent.ToolCallInfo) (bool, error) {
				asked = true
				return false, nil
			}
			r, err := agent.NewRunner(agent.RunnerConfig{
				Provider: chakratest.NewStubProvider(
					chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: tool, Args: core.NewRawJSON([]byte(`{"path":"a.go","symbol":"F"}`))}}},
					chakratest.StubTurn{Text: "done"},
				),
				Tools: src,
				ToolMiddleware: []agent.ToolMiddleware{
					agent.NewTieredApproval(agent.WithDefaultMode(agent.ModeReadOnlyAuto), agent.WithAsk(ask)).WrapToolCall,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "go"}}, nil); err != nil {
				t.Fatal(err)
			}
			if asked {
				t.Errorf("%s asked for approval under read-only-auto", tool)
			}
		})
	}
}
