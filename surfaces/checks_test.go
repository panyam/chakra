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
