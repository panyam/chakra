package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// askFixture is a testdata/asks file. The web UI's tests (asks.test.ts) check
// that the UI builds Result from Schema. These check that the host really
// sends Schema in its ask, and that Result really gets the call run.
type askFixture struct {
	Schema json.RawMessage        `json:"schema"`
	Result core.ElicitationResult `json:"result"`
}

func loadAsk(t *testing.T, name string) askFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "asks", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx askFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func sameJSON(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

// answerAsWeb runs one turn on app and answers its single ask with result, as
// the web UI would over RespondToAsk. It returns the schema the ask carried.
func answerAsWeb(t *testing.T, app *host.App, result core.ElicitationResult) json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events := app.Subscribe(ctx)
	turn := make(chan error, 1)
	go func() { turn <- app.RunTurn(ctx, "go") }()

	var schema json.RawMessage
	for schema == nil {
		select {
		case ev := <-events:
			if ev.Kind == host.HostElicitRequest {
				schema = ev.Elicit.RequestedSchema
				if err := app.RespondToAsk(int(ev.AskID), result, "web"); err != nil {
					t.Fatalf("RespondToAsk: %v", err)
				}
			}
		case <-ctx.Done():
			t.Fatal("no ask was raised")
		}
	}
	if err := <-turn; err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	return schema
}

// TestWebApproveRunsAPlainApproval is #124: the web UI's Approve sent no
// confirm field, which the host reads as a refusal.
func TestWebApproveRunsAPlainApproval(t *testing.T) {
	fx := loadAsk(t, "confirm")
	app, root := askingApp(t)
	if schema := answerAsWeb(t, app, fx.Result); !sameJSON(t, schema, fx.Schema) {
		t.Errorf("the host asked with %s, but the fixture the UI is tested against has %s", schema, fx.Schema)
	}
	if b, err := os.ReadFile(filepath.Join(root, "note.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("an approved write did not land: %q, %v", b, err)
	}
}

// TestApproveWithoutConfirmStillDeclines pins the host's side of the contract.
// The old web answer broke that contract. The host reads accept with no
// confirm as a refusal, so the fix belongs in what the surface sends.
func TestApproveWithoutConfirmStillDeclines(t *testing.T) {
	app, root := askingApp(t)
	answerAsWeb(t, app, core.ElicitationResult{Action: "accept"})
	if _, err := os.Stat(filepath.Join(root, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("a write accepted without confirm ran: %v", err)
	}
}

func TestWebPerHunkAnswerNarrowsTheEdit(t *testing.T) {
	fx := loadAsk(t, "hunks")
	const content = "alpha\nbeta\ngamma\n"
	app, root := askingAppWith(t, fakeModelCalling(t, "edit_file",
		`{"path":"f.txt","expect_hash":"`+files.Hash(content)+`","edits":[{"old":"alpha","new":"ALPHA"},{"old":"beta","new":"BETA"},{"old":"gamma","new":"GAMMA"}]}`))
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if schema := answerAsWeb(t, app, fx.Result); !sameJSON(t, schema, fx.Schema) {
		t.Errorf("the host asked with %s, but the fixture the UI is tested against has %s", schema, fx.Schema)
	}
	b, err := os.ReadFile(filepath.Join(root, "f.txt"))
	if err != nil || string(b) != "ALPHA\nbeta\nGAMMA\n" {
		t.Fatalf("f.txt = %q, %v; want changes 1 and 3 only", b, err)
	}
}

// A policy's question about a file outside the session (#737). Approve in the
// web UI lets the call run.
func TestWebApproveReadsAFileOutsideTheSession(t *testing.T) {
	fx := loadAsk(t, "outside")
	file := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(file, []byte("from outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"path": file})
	if err != nil {
		t.Fatal(err)
	}
	model := fakeModelCalling(t, "read_file", string(args))
	var sent string // the last request, with the tool's result in it
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		r.Body = io.NopCloser(strings.NewReader(sent))
		model.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := writeConfig(t, fmt.Sprintf(`{"model": {"baseUrl": %q, "model": "m"}, "approval": {"mode": "allow", "outside": "ask"}}`, srv.URL))
	app, err := buildApp(appOptions{configPath: cfg, workspace: []string{t.TempDir()}, noCheckpoint: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	if schema := answerAsWeb(t, app, fx.Result); !sameJSON(t, schema, fx.Schema) {
		t.Errorf("the host asked with %s, but the fixture the UI is tested against has %s", schema, fx.Schema)
	}
	if !strings.Contains(sent, "from outside") {
		t.Errorf("an approved read sent the model %s", sent)
	}
}
