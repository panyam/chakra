package lsp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The stub language server runs as a real subprocess, re-executing this test
// binary with LSP_STUB_SCRIPT set.
//
// A stub wired to an in-process pipe would have been less code, but it would
// have skipped exec, argv, working directory, and every part of teardown that
// only exists because there is a process. host.Extension.Close is under test,
// and a test that never spawns anything cannot show a process dying.
// Re-execing the test binary gives us the real path with no fixture binary to
// build and no dependency to add.
const stubEnv = "LSP_STUB_SCRIPT"

// stubDocLogFile is where the stub appends one "method uri" line for every
// didOpen, didClose and documentSymbol it receives, so a test can check what
// the client opened and whether it closed it again.
const stubDocLogFile = ".stub-doc-methods.log"

// stubFoldersFile names the file where the stub records the workspaceFolders
// it was sent. The file is in the stub's working directory, the first root.
const stubFoldersFile = ".stub-workspace-folders.json"

// stubFolderChangesFile gets one line of params per
// workspace/didChangeWorkspaceFolders.
const stubFolderChangesFile = ".stub-folder-changes.log"

func TestMain(m *testing.M) {
	if script := os.Getenv(stubEnv); script != "" {
		runStubServer(script)
		return
	}
	os.Exit(m.Run())
}

// stubScript is what a test tells the stub server to be.
type stubScript struct {
	// Encoding is echoed back as the negotiated positionEncoding. Empty omits
	// the field, as gopls does, and that leaves utf-16 as the operative
	// encoding.
	Encoding string `json:"encoding,omitempty"`

	// Symbols and Diagnostics are keyed by path relative to the stub's working
	// directory, which is the first root. The key "*" matches any file. A
	// multi-root test needs that, because a file in the second folder has no
	// stable relative name from the first.
	Symbols     map[string][]documentSymbol `json:"symbols,omitempty"`
	Definition  []location                  `json:"definition,omitempty"`
	References  []location                  `json:"references,omitempty"`
	Diagnostics map[string][]diagnostic     `json:"diagnostics,omitempty"`

	// PublishDelayMs delays every publishDiagnostics, for testing the wait.
	PublishDelayMs int `json:"publishDelayMs,omitempty"`

	// NoPublish suppresses diagnostics entirely, so a refresh times out.
	NoPublish bool `json:"noPublish,omitempty"`

	// EmptyFirst publishes an empty set immediately and the real one after
	// PublishDelayMs, as rust-analyzer does. Its first publication after a
	// change is a provisional clear, not an answer.
	EmptyFirst bool `json:"emptyFirst,omitempty"`

	// PublishOnOpenOnly ignores didChange, like clangd given content it
	// already has.
	PublishOnOpenOnly bool `json:"publishOnOpenOnly,omitempty"`

	// PublishOnSaveOnly ignores didOpen and didChange entirely and publishes
	// only on didSave, as rust-analyzer does. Its cargo check runs on save, and
	// a change alone produces nothing at all.
	PublishOnSaveOnly bool `json:"publishOnSaveOnly,omitempty"`

	// BusyAroundPublish brackets the delayed publication in work-done progress,
	// so the server is visibly working while the caller waits.
	BusyAroundPublish bool `json:"busyAroundPublish,omitempty"`

	// IgnoreMethods names requests the server reads and never answers, while
	// keeping the connection open. This is the wedge case. The read loop has
	// nothing to fail on, so without a bound on the call the caller waits for
	// ever.
	IgnoreMethods []string `json:"ignoreMethods,omitempty"`

	// SymbolsOnlyWhenOpen answers documentSymbol with nothing for a document
	// that isn't open, like a server that only knows about files it was given.
	SymbolsOnlyWhenOpen bool `json:"symbolsOnlyWhenOpen,omitempty"`

	// Ripples are diagnostics the server publishes for other files after
	// any change, RippleDelayMs later, as gopls reports a broken caller in
	// cart.go a little after an edit to money.go. Keyed as Diagnostics.
	Ripples       map[string][]diagnostic `json:"ripples,omitempty"`
	RippleDelayMs int                     `json:"rippleDelayMs,omitempty"`

	// IgnoreShutdown makes the server refuse to exit politely, so a test can
	// reach the kill path in client.close.
	IgnoreShutdown bool `json:"ignoreShutdown,omitempty"`
}

// runStubServer speaks just enough LSP to drive this package's tests.
func runStubServer(script string) {
	var s stubScript
	if err := json.Unmarshal([]byte(script), &s); err != nil {
		os.Exit(2)
	}
	in := bufio.NewReader(os.Stdin)
	out := os.Stdout
	root, _ := os.Getwd()

	// A publish can emit twice and runs on its own goroutine, so frames need
	// serializing or a header and a body interleave into a stream the client
	// cannot resynchronize.
	var writeMu sync.Mutex
	send := func(msg *message) {
		body, err := json.Marshal(msg)
		if err != nil {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		fmt.Fprintf(out, "Content-Length: %d\r\n\r\n", len(body))
		out.Write(body)
	}
	emit := func(uri string, diags []diagnostic) {
		params, _ := json.Marshal(map[string]any{"uri": uri, "diagnostics": diags})
		send(&message{JSONRPC: "2.0", Method: "textDocument/publishDiagnostics", Params: params})
	}
	progress := func(kind string) {
		params, _ := json.Marshal(map[string]any{"token": "stub/check", "value": map[string]any{"kind": kind}})
		send(&message{JSONRPC: "2.0", Method: "$/progress", Params: params})
	}
	publish := func(uri string) {
		diags, ok := s.Diagnostics[stubRel(root, uri)]
		if !ok {
			diags = s.Diagnostics["*"]
		}
		if diags == nil {
			diags = []diagnostic{}
		}
		if s.EmptyFirst {
			emit(uri, []diagnostic{})
		}
		if s.BusyAroundPublish {
			progress("begin")
		}
		if s.PublishDelayMs > 0 {
			time.Sleep(time.Duration(s.PublishDelayMs) * time.Millisecond)
		}
		if s.BusyAroundPublish {
			progress("end")
		}
		emit(uri, diags)
	}

	open := map[string]bool{}
	docURI := func(params json.RawMessage) string {
		var p struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		}
		_ = json.Unmarshal(params, &p)
		return p.TextDocument.URI
	}
	logDoc := func(method, uri string) {
		f, err := os.OpenFile(filepath.Join(root, stubDocLogFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		fmt.Fprintf(f, "%s %s\n", method, stubRel(root, uri))
		f.Close()
	}

	for {
		frame, err := readFrame(in)
		if err != nil {
			// A well-behaved server stops when stdin closes, so a stub that
			// exits here would never reach the kill path. A wedged
			// server ignores the pipe closing too.
			if s.IgnoreShutdown {
				time.Sleep(time.Hour)
			}
			return
		}
		var msg message
		if json.Unmarshal(frame, &msg) != nil {
			continue
		}
		ignored := false
		for _, m := range s.IgnoreMethods {
			if m == msg.Method {
				ignored = true
			}
		}
		if ignored {
			continue
		}
		reply := func(result any) {
			if msg.ID == nil {
				return
			}
			raw, _ := json.Marshal(result)
			send(&message{JSONRPC: "2.0", ID: msg.ID, Result: raw})
		}

		switch msg.Method {
		case "textDocument/didOpen", "textDocument/didClose", "textDocument/documentSymbol":
			uri := docURI(msg.Params)
			logDoc(msg.Method, uri)
			open[uri] = msg.Method != "textDocument/didClose" && (open[uri] || msg.Method == "textDocument/didOpen")
		}

		switch msg.Method {
		case "initialize":
			// Record what the client actually put on the wire, so a test can
			// assert the folders were sent rather than only that the client
			// holds them in a field.
			var ip struct {
				WorkspaceFolders []struct {
					URI string `json:"uri"`
				} `json:"workspaceFolders"`
			}
			if json.Unmarshal(msg.Params, &ip) == nil {
				var got []string
				for _, f := range ip.WorkspaceFolders {
					got = append(got, f.URI)
				}
				if b, err := json.Marshal(got); err == nil {
					_ = os.WriteFile(filepath.Join(root, stubFoldersFile), b, 0o644)
				}
			}
			caps := map[string]any{}
			if s.Encoding != "" {
				caps["positionEncoding"] = s.Encoding
			}
			reply(map[string]any{"capabilities": caps})
		case "workspace/didChangeWorkspaceFolders":
			if f, err := os.OpenFile(filepath.Join(root, stubFolderChangesFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				fmt.Fprintf(f, "%s\n", msg.Params)
				f.Close()
			}
		case "textDocument/didSave":
			if s.NoPublish || !s.PublishOnSaveOnly {
				continue
			}
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			go publish(p.TextDocument.URI)
		case "textDocument/didOpen", "textDocument/didChange":
			if s.NoPublish || s.PublishOnSaveOnly {
				continue
			}
			if s.PublishOnOpenOnly && msg.Method == "textDocument/didChange" {
				continue
			}
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			go publish(p.TextDocument.URI)
			if len(s.Ripples) > 0 {
				go func() {
					time.Sleep(time.Duration(s.RippleDelayMs) * time.Millisecond)
					for rel, d := range s.Ripples {
						emit((&url.URL{Scheme: "file", Path: filepath.Join(root, rel)}).String(), d)
					}
				}()
			}
		case "textDocument/documentSymbol":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			syms, ok := s.Symbols[stubRel(root, p.TextDocument.URI)]
			if !ok {
				syms = s.Symbols["*"]
			}
			if s.SymbolsOnlyWhenOpen && !open[p.TextDocument.URI] {
				syms = nil
			}
			if syms == nil {
				syms = []documentSymbol{}
			}
			reply(syms)
		case "textDocument/definition":
			reply(s.Definition)
		case "textDocument/references":
			reply(s.References)
		case "shutdown":
			if s.IgnoreShutdown {
				continue
			}
			reply(nil)
		case "exit":
			if s.IgnoreShutdown {
				continue
			}
			return
		}
	}
}

func stubRel(root, uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, filepath.FromSlash(u.Path))
	if err != nil {
		return ""
	}
	return rel
}

// stubSpec builds a ServerSpec that re-executes this test binary as the stub.
func stubSpec(t *testing.T, s stubScript) ServerSpec {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal script: %v", err)
	}
	// The child inherits this process's environment, so setting it here
	// flips the re-executed binary into server mode.
	t.Setenv(stubEnv, string(raw))
	return ServerSpec{
		Command:    []string{os.Args[0]},
		Extensions: []string{".go"},
		LanguageID: "go",
	}
}

// workspace writes files into a temp dir and returns its path.
func workspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// t.TempDir on darwin hands back a /var symlink to /private/var, and the
	// server reports URIs under the resolved path. Comparing the two as text
	// would make every relFromURI in these tests fail for a reason that has
	// nothing to do with the code under test.
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}
