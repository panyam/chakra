package surfaces

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/ext/lsp"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

const echoServerEnv = "SURFACES_TEST_LANGUAGE_SERVER"

// TestEchoLanguageServer is not a test. Run in a child process with
// echoServerEnv set, it is a language server that reports each document's first
// line as an error, so a test can tell which version of a file it was sent.
func TestEchoLanguageServer(t *testing.T) {
	if os.Getenv(echoServerEnv) == "" {
		t.Skip("runs only as a child process")
	}
	send := func(v map[string]any) {
		v["jsonrpc"] = "2.0"
		b, _ := json.Marshal(v)
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(b), b)
	}
	in := bufio.NewReader(os.Stdin)
	for {
		head, err := textproto.NewReader(in).ReadMIMEHeader()
		if err != nil {
			os.Exit(0)
		}
		n, _ := strconv.Atoi(head.Get("Content-Length"))
		body := make([]byte, n)
		if _, err := io.ReadFull(in, body); err != nil {
			os.Exit(0)
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				TextDocument struct {
					URI     string `json:"uri"`
					Version int    `json:"version"`
					Text    string `json:"text"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			} `json:"params"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			os.Exit(1)
		}
		text := m.Params.TextDocument.Text
		switch m.Method {
		case "initialize":
			send(map[string]any{"id": m.ID, "result": map[string]any{"capabilities": map[string]any{}}})
			continue
		case "textDocument/didChange":
			text = m.Params.ContentChanges[0].Text
		case "textDocument/didOpen":
		default:
			if m.ID != nil {
				send(map[string]any{"id": m.ID, "result": nil})
			}
			continue
		}
		line, _, _ := strings.Cut(text, "\n")
		zero := map[string]any{"line": 0, "character": 0}
		send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{
			"uri": m.Params.TextDocument.URI, "version": m.Params.TextDocument.Version,
			"diagnostics": []map[string]any{{"range": map[string]any{"start": zero, "end": zero}, "severity": 1, "message": "server saw: " + line}},
		}})
	}
}

// toolResults runs one turn over cfg in which the model makes each call in its
// own step, and returns each call's result text.
func toolResults(t *testing.T, cfg WorkspaceConfig, calls ...agent.ToolCall) []string {
	t.Helper()
	exts, err := WorkspaceExtensions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var turns []chakratest.StubTurn
	for _, c := range calls {
		turns = append(turns, chakratest.StubTurn{ToolCalls: []agent.ToolCall{c}})
	}
	app, err := host.NewApp(
		&host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test", Approval: &host.ApprovalConfig{Mode: "allow"}},
		io.Discard, strings.NewReader(""),
		host.WithProvider(chakratest.NewStubProvider(append(turns, chakratest.StubTurn{Text: "done"})...)),
		host.WithExtension(exts...),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := app.Subscribe(ctx)
	done := make(chan error, 1)
	go func() { done <- app.RunTurn(ctx, "go") }()
	var out []string
	for len(out) < len(calls) {
		select {
		case ev := <-events:
			if ev.Kind != host.HostRunnerEvent || ev.RunnerEvent.ToolResult == nil {
				continue
			}
			var parts []string
			for _, c := range ev.RunnerEvent.ToolResult.Content {
				parts = append(parts, c.Text)
			}
			out = append(out, strings.Join(parts, "\n"))
		case <-time.After(30 * time.Second):
			t.Fatalf("%d of %d results arrived", len(out), len(calls))
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return out
}

func call(id, name string, args map[string]any) agent.ToolCall {
	b, _ := json.Marshal(args)
	return agent.ToolCall{ID: id, Name: name, Args: core.NewRawJSON(b)}
}

// The language server has to check the file the formatter left, or its line
// numbers point into text that is no longer there.
func TestTheLanguageServerChecksTheFormattedFile(t *testing.T) {
	t.Setenv(echoServerEnv, "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	fx, err := files.New(files.Config{Roots: []string{ws}})
	if err != nil {
		t.Fatal(err)
	}
	got := toolResults(t, WorkspaceConfig{
		Roots:           []string{ws},
		CheckpointStore: t.TempDir(),
		LanguageServers: []lsp.ServerSpec{{Command: []string{self, "-test.run=^TestEchoLanguageServer$"}, Extensions: []string{".txt"}}},
		Exec: &exec.Config{
			Sandbox:    exec.Unconfined(),
			Formatters: []exec.CheckSpec{{Name: "tidy", Argv: []string{"sh", "-c", `echo tidy > "$0"`, "{file}"}}},
			Writes:     []exec.WriteSpec{{Tool: "write_file", Paths: fx.WritePaths}},
		},
	}, call("c1", "write_file", map[string]any{"path": "a.txt", "content": "messy\n"}))[0]
	if !strings.Contains(got, "Formatter tidy") || !strings.Contains(got, "server saw: tidy") || strings.Contains(got, "server saw: messy") {
		t.Errorf("result:\n%s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "a.txt")); string(b) != "tidy\n" {
		t.Errorf("file = %q", b)
	}
}

// checksConfig loads body as the workspace file's exec section.
func checksConfig(t *testing.T, ws, body string) WorkspaceConfig {
	t.Helper()
	cfg := WorkspaceConfig{Roots: []string{ws}, CheckpointStore: t.TempDir()}
	if err := cfg.LoadFile(writeWorkspaceFile(t, `{"exec": {"sandbox": "unconfined", `+body+`}}`)); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestWorkspaceFileChecksRunAfterEachFileTool(t *testing.T) {
	ws := t.TempDir()
	cfg := checksConfig(t, ws, `
		"formatters": [{"name": "tidy", "argv": ["sh", "-c", "sed s/messy/tidy/ \"$0\" > \"$0.tmp\" && mv \"$0.tmp\" \"$0\"", "{file}"], "extensions": [".txt"], "timeout": "20s"}],
		"checks": [{"name": "count", "argv": ["sh", "-c", "ls *.txt | wc -l; exit 1"], "extensions": [".txt"]}]`)
	if got := cfg.Exec.Formatters[0].Timeout; got != 20*time.Second {
		t.Errorf("timeout = %v", got)
	}
	patch := "*** Begin Patch\n*** Update File: a.txt\n-two\n+messy two\n*** Add File: b.txt\n+b\n*** End Patch"
	got := toolResults(t, cfg,
		call("c1", "write_file", map[string]any{"path": "a.txt", "content": "messy\ntwo\n"}),
		call("c2", "edit_file", map[string]any{"path": "a.txt", "expect_hash": files.Hash("tidy\ntwo\n"), "edits": []map[string]any{{"old": "tidy", "new": "messy one"}}}),
		call("c3", "apply_patch", map[string]any{"input": patch}),
		call("c4", "delete_file", map[string]any{"path": "b.txt", "expect_hash": files.Hash("b\n")}),
		call("c5", "write_file", map[string]any{"path": "a.md", "content": "messy"}),
	)
	for i, want := range [][]string{
		{"Formatter tidy", "rewrote", "Check count"},
		{"Formatter tidy", "rewrote", "Check count"},
		{"Formatter tidy", "rewrote", "Check count"},
		{"Check count"},
		nil,
	} {
		for _, w := range want {
			if !strings.Contains(got[i], w) {
				t.Errorf("call %d has no %q:\n%s", i+1, w, got[i])
			}
		}
	}
	if strings.Contains(got[3], "Formatter") {
		t.Errorf("the formatter reported a deleted file:\n%s", got[3])
	}
	if strings.Contains(got[4], "Check count") || strings.Contains(got[4], "Formatter") {
		t.Errorf("a .md write ran a .txt check:\n%s", got[4])
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "a.txt")); string(b) != "tidy one\ntidy two\n" {
		t.Errorf("a.txt = %q", b)
	}
}

// Both cases of the switch: the tool is there only when the file asks for it,
// and a file with no checks gets the same tools as before.
func TestWorkspaceFileCheckSwitch(t *testing.T) {
	const check = `"checks": [{"name": "lint", "argv": ["true"]}]`
	const command = `"commands": [{"name": "ok", "argv": ["true"], "description": "ok"}]`
	for body, want := range map[string]string{
		check:                           "",
		check + `, "checkSwitch": true`: exec.SetChecksTool,
		command:                         "run_ok",
	} {
		exts, err := WorkspaceExtensions(checksConfig(t, t.TempDir(), body))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range exts {
			ex, ok := e.(*exec.Extension)
			if !ok {
				continue
			}
			if hooked := len(ex.Middleware()) > 0; hooked != strings.Contains(body, "checks") {
				t.Errorf("%s: middleware = %v", body, hooked)
			}
			src, err := ex.Tools()
			if err != nil {
				t.Fatal(err)
			}
			if src == nil {
				continue
			}
			defs, err := src.Tools(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range defs {
				names = append(names, d.Name)
			}
		}
		if got := strings.Join(names, ","); got != want {
			t.Errorf("%s: tools = %q, want %q", body, got, want)
		}
	}
}

func TestWorkspaceFileRejectsABadCheck(t *testing.T) {
	for body, want := range map[string]string{
		`"checks": [{"name": "vet", "argv": ["go", "vet"], "extension": [".go"]}]`: `"extension"`,
		`"formaters": []`: `"formaters"`,
		`"formatters": [{"name": "fmt", "argv": ["gofmt"], "timeout": "soon"}]`:                    "exec.formatters[fmt].timeout",
		`"checks": [{"name": "vet", "argv": ["go"], "timeout": "soon"}]`:                           "exec.checks[vet].timeout",
		`"commands": [{"name": "ok", "argv": ["true"], "description": "ok"}], "checkSwitch": true`: "CheckSwitch",
	} {
		cfg := WorkspaceConfig{Roots: []string{t.TempDir()}, CheckpointStore: t.TempDir()}
		err := cfg.LoadFile(writeWorkspaceFile(t, `{"exec": {"sandbox": "unconfined", `+body+`}}`))
		if err == nil {
			_, err = WorkspaceExtensions(cfg)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want one naming %s", body, err, want)
		}
	}
}
