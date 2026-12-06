package host

import (
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// scanServer's scan_file takes one file and returns what it decoded.
func scanServer(t *testing.T) string {
	t.Helper()
	srv := server.NewServer(core.ServerInfo{Name: "files", Version: "0.1.0"})
	srv.RegisterTool(core.ToolDef{Name: "scan_file", InputSchema: map[string]any{"type": "object",
		"properties": map[string]any{"file": core.FileInputProperty(core.FileInputDescriptor{})}, "required": []string{"file"}}},
		func(_ core.ToolContext, req core.ToolRequest) (core.ToolResponse, error) {
			var in struct{ File string }
			_ = req.Bind(&in)
			data, _, name, err := core.DecodeDataURI(in.File)
			if err != nil {
				return core.TextResult("not a data URI: " + in.File), nil
			}
			return core.TextResult(name + ": " + string(data)), nil
		})
	ts := httptest.NewServer(srv.Handler(server.WithStreamableHTTP(true)))
	t.Cleanup(ts.Close)
	return ts.URL
}

func fileApp(t *testing.T, roots ...string) *App {
	t.Helper()
	cfg := testConfig(scanServer(t))
	cfg.Roots = roots
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

func scan(t *testing.T, app *App, path string) (string, bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := app.sources.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := app.sources.Call(ctx, "scan_file", map[string]any{"file": path})
	if err != nil {
		t.Fatalf("scan_file: %v", err)
	}
	return res.Content[0].Text, res.IsError
}

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func fileArg(t *testing.T, app *App) map[string]any {
	t.Helper()
	defs, err := app.sources.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Name == "scan_file" {
			return d.InputSchema.(map[string]any)["properties"].(map[string]any)["file"].(map[string]any)
		}
	}
	t.Fatal("no scan_file")
	return nil
}

func TestWithRootsTheModelSendsAFileByPath(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "code.txt", "7f3a91c2")
	app := fileApp(t, root)

	if desc, _ := fileArg(t, app)["description"].(string); !strings.Contains(desc, "Path of a file") {
		t.Errorf("file argument = %v, want a path", fileArg(t, app))
	}
	if text, isErr := scan(t, app, "code.txt"); isErr || text != "code.txt: 7f3a91c2" {
		t.Errorf("scan_file code.txt = %q (error %v), want the file's contents", text, isErr)
	}
}

func TestWithoutRootsTheHostDeclaresNoFileInputs(t *testing.T) {
	app := fileApp(t)
	arg := fileArg(t, app)
	if _, ok := arg[core.FileInputSchemaKey]; ok || arg["description"] != nil {
		t.Errorf("file argument = %v, want the server's plain uri string", arg)
	}
}

func TestPathsOutsideTheRootsAreRefused(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := writeFile(t, outside, "secret.txt", "do not send")
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	app := fileApp(t, root)
	for _, p := range []string{secret, "../" + filepath.Base(outside) + "/secret.txt", "link.txt"} {
		if text, isErr := scan(t, app, p); !isErr || strings.Contains(text, "do not send") {
			t.Errorf("scan_file %s = %q (error %v), want a refusal", p, text, isErr)
		}
	}
}

func TestARootAddedLaterCountsFromTheNextCall(t *testing.T) {
	root, extra := t.TempDir(), t.TempDir()
	notes := writeFile(t, extra, "notes.txt", "added later")
	app := fileApp(t, root)
	if _, isErr := scan(t, app, notes); !isErr {
		t.Fatal("before SetRoots: want a refusal")
	}
	if err := app.SetRoots(context.Background(), root, extra); err != nil {
		t.Fatal(err)
	}
	if text, isErr := scan(t, app, notes); isErr || text != "notes.txt: added later" {
		t.Errorf("after SetRoots: %q (error %v), want the file", text, isErr)
	}
}
