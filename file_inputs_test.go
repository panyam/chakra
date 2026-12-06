package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// fileServer has scan_file (one text file, up to 1 KB) and scan_files (a
// list of any files). Each returns what it decoded, and calls counts how
// often the server ran.
func fileServer(calls *atomic.Int32) *server.Server {
	srv := server.NewServer(core.ServerInfo{Name: "files", Version: "0.1.0"})
	max := 1024
	decode := func(v any) string {
		data, mt, name, err := core.DecodeDataURI(v.(string))
		if err != nil {
			return "not a data URI: " + v.(string)
		}
		return name + " " + mt + " " + string(data)
	}
	srv.RegisterTool(core.ToolDef{Name: "scan_file", InputSchema: map[string]any{"type": "object",
		"properties": map[string]any{"file": core.FileInputProperty(core.FileInputDescriptor{Accept: []string{"text/plain"}, MaxSize: &max})}, "required": []string{"file"}}},
		func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
			calls.Add(1)
			var in struct{ File string }
			_ = req.Bind(&in)
			return core.TextResult(decode(in.File)), nil
		})
	srv.RegisterTool(core.ToolDef{Name: "scan_files", InputSchema: map[string]any{"type": "object",
		"properties": map[string]any{"files": core.FileInputArrayProperty(core.FileInputDescriptor{})}}},
		func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
			calls.Add(1)
			var in struct{ Files []string }
			_ = req.Bind(&in)
			var got []string
			for _, f := range in.Files {
				got = append(got, decode(f))
			}
			return core.TextResult(strings.Join(got, "; ")), nil
		})
	return srv
}

// workspace writes files into a temp dir and returns a resolver confined to
// it, like a host's roots.
func workspace(t *testing.T, files map[string]string) func(string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return func(p string) (string, error) {
		if filepath.IsAbs(p) || strings.HasPrefix(filepath.Clean(p), "..") {
			return "", errors.New("outside the workspace")
		}
		return filepath.Join(dir, p), nil
	}
}

func fileSource(t *testing.T, calls *atomic.Int32, opts ...ClientSourceOption) *ClientSource {
	t.Helper()
	c := connectClient(t, startServer(t, fileServer(calls)).URL, client.WithFileInputs())
	src := NewClientSource(c, opts...)
	if _, err := src.Tools(t.Context()); err != nil {
		t.Fatal(err)
	}
	return src
}

func props(t *testing.T, src ToolSource, tool string) map[string]any {
	t.Helper()
	defs, err := src.Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Name == tool {
			return d.InputSchema.(map[string]any)["properties"].(map[string]any)
		}
	}
	t.Fatalf("no tool %s", tool)
	return nil
}

func TestFileArgumentsShowAsPaths(t *testing.T) {
	var calls atomic.Int32
	src := fileSource(t, &calls, WithFileInputs(workspace(t, nil)))

	file := props(t, src, "scan_file")["file"].(map[string]any)
	if _, ok := file[core.FileInputSchemaKey]; ok || file["type"] != "string" {
		t.Errorf("file = %v, want a plain string without x-mcp-file", file)
	}
	desc, _ := file["description"].(string)
	for _, want := range []string{"Path of a file in your workspace", "Accepts text/plain", "Up to 1 KB"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description = %q, want %q", desc, want)
		}
	}
	files := props(t, src, "scan_files")["files"].(map[string]any)
	if files["type"] != "array" || files["items"].(map[string]any)["type"] != "string" {
		t.Errorf("files = %v, want an array of path strings", files)
	}
}

func TestAPathReachesTheServerAsADataURI(t *testing.T) {
	var calls atomic.Int32
	src := fileSource(t, &calls, WithFileInputs(workspace(t, map[string]string{"code.txt": "7f3a91c2", "b.txt": "two"})))

	text, _, isErr := callText(t, src, "scan_file", map[string]any{"file": "code.txt"})
	if isErr || text != "code.txt text/plain 7f3a91c2" {
		t.Errorf("scan_file = %q (error %v), want the file's name, type and bytes", text, isErr)
	}
	text, _, _ = callText(t, src, "scan_files", map[string]any{"files": []any{"code.txt", "b.txt"}})
	if !strings.Contains(text, "code.txt") || !strings.Contains(text, "b.txt") || !strings.Contains(text, "two") {
		t.Errorf("scan_files = %q, want both files", text)
	}
}

func TestABadFileNeverReachesTheServer(t *testing.T) {
	var calls atomic.Int32
	src := fileSource(t, &calls, WithFileInputs(workspace(t, map[string]string{
		"pic.png": "\x89PNG\r\n\x1a\n", "big.txt": strings.Repeat("x", 2048),
	})))
	for _, tc := range []struct{ path, want string }{
		{"pic.png", "image/png"},
		{"big.txt", "size"},
		{"../etc/passwd", "outside the workspace"},
		{"missing.txt", "missing.txt"},
	} {
		text, _, isErr := callText(t, src, "scan_file", map[string]any{"file": tc.path})
		if !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("scan_file %s = %q (error %v), want an error naming %q", tc.path, text, isErr, tc.want)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server ran %d times, want 0", n)
	}
}

func TestWithoutTheOptionAPathGoesThroughUnchanged(t *testing.T) {
	var calls atomic.Int32
	src := fileSource(t, &calls)
	if _, ok := props(t, src, "scan_file")["file"].(map[string]any)[core.FileInputSchemaKey]; !ok {
		t.Error("without WithFileInputs, want the server's x-mcp-file schema as is")
	}
	if text, _, _ := callText(t, src, "scan_file", map[string]any{"file": "code.txt"}); text != "not a data URI: code.txt" {
		t.Errorf("scan_file = %q, want the path passed through", text)
	}
}
