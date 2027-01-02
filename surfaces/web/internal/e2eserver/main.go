// Command e2eserver serves agentweb's page and API for the Playwright checks in
// web/e2e. Chat has two connections, each over a StubProvider, so the header's
// model picker has a choice to show. A "coding" product is served at /code/
// over a stub as well. Its first turn starts a fake tty process, which prints
// colours and a redrawn progress line, for the terminal view (#218). Nothing
// needs a key or a network.
//
// An "element" product backs the <chakra-chat> checks (#314). Its first turn
// asks to run a lookup tool, which needs approval, then thinks and answers.
// The tool's result carries structured content for the card check (#496),
// and a second turn answers with text alone.
// A "markdown" product says something, runs the tool, then answers with a
// table, code and a diagram (#746).
// A "results" product's tools return a picture, JSON, a failure and a long log
// that the host offloads (#746).
// With -pages-addr, the server also serves web/e2e/pages on a second port.
// So those pages load the element and call the API across origins, the way a
// page from another app does.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	web "github.com/panyam/chakra/surfaces/web"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/servicekit/middleware"
)

func chatApp() (*host.App, error) {
	cfg := &host.Config{Connections: &host.ConnectionsConfig{
		Active: "local",
		Connections: map[string]host.ConnectionConfig{
			"local":    {Type: "lmstudio", Model: "qwen"},
			"deepseek": {Type: "openai", Model: "deepseek-chat"},
		},
	}}
	build := func(host.ConnectionConfig) (agent.Provider, error) {
		return chakratest.NewStubProvider(chakratest.StubTurn{Text: "on it"}), nil
	}
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProviderBuilder(build))
}

// ttyText is what the fake process prints: a green word, then a progress line
// redrawn in place with a carriage return.
const ttyText = "\x1b[32mgreen-ok\x1b[0m\r\nprogress 10%\rprogress 100%\r\n"

// fakeProcs offers run_demo, which "starts" process p1 and reports its output
// the way ext/exec reports a tty process. p1 keeps running, and it echoes
// what the terminal view types and how it resizes the terminal.
type fakeProcs struct {
	host.BaseExtension
	mu     sync.Mutex
	report func(host.ProcessOutput)
}

func (f *fakeProcs) Name() string { return "e2e-procs" }

func (f *fakeProcs) SetProcessOutput(report func(host.ProcessOutput)) {
	f.mu.Lock()
	f.report = report
	f.mu.Unlock()
}

func (f *fakeProcs) out(text string) {
	f.mu.Lock()
	report := f.report
	f.mu.Unlock()
	if report != nil {
		report(host.ProcessOutput{Source: "e2e-procs", ID: "p1", Command: "demo", Text: text, TTY: true, Cols: 80, Rows: 6})
	}
}

// ResizeProcess implements host.ProcessController.
func (f *fakeProcs) ResizeProcess(id string, cols, rows int) error {
	f.out(fmt.Sprintf("\r\nresized to %dx%d\r\n", cols, rows))
	return nil
}

// WriteProcess implements host.ProcessController.
func (f *fakeProcs) WriteProcess(id, data string) error {
	f.out("\r\ntyped: " + data + "\r\n")
	return nil
}

func (f *fakeProcs) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	def := core.ToolDef{Name: "run_demo", Description: "starts a demo process", InputSchema: map[string]any{"type": "object"}}
	err := src.AddToolFunc(def, func(context.Context, map[string]any) (*core.ToolResult, error) {
		f.out(ttyText)
		return &core.ToolResult{
			Content:           []core.Content{{Type: "text", Text: "$ demo"}},
			StructuredContent: map[string]any{"session_id": "p1", "running": true},
		}, nil
	})
	return src, err
}

func codingApp(context.Context, web.SessionSpec) (*host.App, error) {
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "coding", Model: "stub-coder"}}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "run_demo", Args: core.NewRawJSON([]byte(`{}`))}}},
		chakratest.StubTurn{Text: "demo done"},
	)
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithExtension(&fakeProcs{}))
}

// lookupTool offers the element product's one tool.
type lookupTool struct{ host.BaseExtension }

func (lookupTool) Name() string { return "e2e-lookup" }

func (lookupTool) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	def := core.ToolDef{Name: "lookup", Description: "looks something up", InputSchema: map[string]any{"type": "object"}}
	err := src.AddToolFunc(def, func(context.Context, map[string]any) (*core.ToolResult, error) {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "42"}}, StructuredContent: map[string]any{"answer": 42}}, nil
	})
	return src, err
}

func elementApp(context.Context, web.SessionSpec) (*host.App, error) {
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "element", Model: "stub-element"}, Approval: &host.ApprovalConfig{Mode: "ask"}}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "l1", Name: "lookup", Args: core.NewRawJSON([]byte(`{}`))}}},
		chakratest.StubTurn{Deltas: []agent.Delta{
			{Kind: agent.DeltaReasoning, Text: "the tool said 42"},
			{Kind: agent.DeltaText, Text: "The answer is 42."},
		}},
		chakratest.StubTurn{Text: "Still 42."},
	)
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithExtension(lookupTool{}),
		host.WithElicitationUI(awaitSurface))
}

func markdownApp(context.Context, web.SessionSpec) (*host.App, error) {
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "markdown", Model: "stub-markdown"}}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "Let me **look**.", ToolCalls: []agent.ToolCall{{ID: "l1", Name: "lookup", Args: core.NewRawJSON([]byte(`{}`))}}},
		chakratest.StubTurn{Text: "## Binaries\n\n| name | path |\n|---|---|\n| agentchat | `surfaces/chat` |\n\n```go\nfunc main() {}\n```\n\n```mermaid\ngraph LR\n  main --> chat\n```\n"},
	)
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithExtension(lookupTool{}))
}

// resultTools offers the results product's tools.
type resultTools struct{ host.BaseExtension }

func (resultTools) Name() string { return "e2e-results" }

// dotPNG is a picture of one pixel.
const dotPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

func (resultTools) Tools() (agent.ToolSource, error) {
	var rows strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&rows, "row %d\n", i)
	}
	results := map[string]core.ToolResult{
		"picture": {Content: []core.Content{{Type: "image", MimeType: "image/png", Data: dotPNG, Name: "dot"}}},
		"list":    {Content: []core.Content{{Type: "text", Text: `[{"id":1,"title":"first"}]`}}},
		"check":   {IsError: true, Content: []core.Content{{Type: "text", Text: "argument not permitted"}}},
		"logs":    {Content: []core.Content{{Type: "text", Text: rows.String()}}},
	}
	src := agent.NewFuncSource()
	for name, res := range results {
		def := core.ToolDef{Name: name, Description: name, InputSchema: map[string]any{"type": "object"}}
		if err := src.AddToolFunc(def, func(context.Context, map[string]any) (*core.ToolResult, error) { return &res, nil }); err != nil {
			return nil, err
		}
	}
	return src, nil
}

func resultsApp(context.Context, web.SessionSpec) (*host.App, error) {
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "results", Model: "stub-results"}, Offload: &host.OffloadConfig{}}
	var turns []chakratest.StubTurn
	for _, name := range []string{"picture", "list", "check", "logs"} {
		turns = append(turns, chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "r-" + name, Name: name, Args: core.NewRawJSON([]byte(`{}`))}}})
	}
	turns = append(turns, chakratest.StubTurn{Text: "All four ran."}, chakratest.StubTurn{Text: "You're welcome."})
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider(turns...)), host.WithExtension(resultTools{}))
}

// awaitSurface never answers an ask, so the browser's RespondToAsk does, as
// in agentweb. The default terminal responder reads empty input and declines.
func awaitSurface(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}

// pagesHandler serves the pages in dir. They name the server as 127.0.0.1:8099,
// and each page and script is served with addr in its place, so a run on
// other ports (scripts/ci.sh picks free ones) still reaches this server.
func pagesHandler(dir, addr string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ".html") && !strings.HasSuffix(r.URL.Path, ".js") {
			files.ServeHTTP(w, r)
			return
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path.Clean("/"+r.URL.Path))))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		io.WriteString(w, strings.ReplaceAll(string(b), "127.0.0.1:8099", addr))
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "address to listen on")
	pagesAddr := flag.String("pages-addr", "", "address to serve web/e2e/pages on, a second origin for the <chakra-chat> checks")
	flag.Parse()

	mgr := web.NewSessionManager(func(context.Context) (*host.App, error) { return chatApp() })
	def, err := chatApp()
	if err != nil {
		log.Fatal(err)
	}
	mgr.SetDefault(def)
	defer mgr.CloseAll()
	h := web.HandlerWithSessions(mgr,
		web.WithProduct(web.Product{Name: "coding", Path: "/code/", Build: codingApp}),
		web.WithProduct(web.Product{Name: "repos", Path: "/repos/", Build: codingApp, Sources: func(context.Context) []web.Source {
			return []web.Source{
				{ID: "/w/api/main", Name: "api/main", Detail: "/w/api/main", Branch: "main"},
				{ID: "/w/app/main", Name: "app/main", Detail: "/w/app/main", Branch: "fix-login"},
				{ID: "/w/notes", Name: "notes", Detail: "/w/notes"},
			}
		}}),
		server.WithPresets(server.Presets{
			List: func() []server.Preset {
				return []server.Preset{{Name: "coding", Description: "Edits the code and runs its tests"}, {Name: "reviewer", Description: "Reviews the code and can't edit it"}}
			},
			Check: func(string) error { return nil },
		}),
		web.WithProduct(web.Product{Name: "element", Build: elementApp}),
		web.WithProduct(web.Product{Name: "markdown", Build: markdownApp}),
		web.WithProduct(web.Product{Name: "results", Build: resultsApp}),
		web.WithLinks(web.Links{Addresses: func() []string { return []string{"http://" + *addr, "https://devbox.example.com"} }}))
	// agentweb's CORS layer, so the pages on the second origin can call in.
	h = middleware.CORS(middleware.NewOriginChecker([]string{"localhost"}),
		middleware.CORSAllowHeaders("Content-Type", "Connect-Protocol-Version", "Connect-Timeout-Ms"))(h)
	if *pagesAddr != "" {
		go func() {
			log.Printf("e2eserver: pages on http://%s/", *pagesAddr)
			log.Fatal(http.ListenAndServe(*pagesAddr, pagesHandler("web/e2e/pages", *addr)))
		}()
	}
	log.Printf("e2eserver: listening on http://%s/", *addr)
	log.Fatal(http.ListenAndServe(*addr, h))
}
