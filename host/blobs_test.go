package host

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// blobTools has one tool that returns a 500 KB screenshot and one that
// returns a long log.
type blobTools struct{ picture, log string }

func (b blobTools) Tools(context.Context) ([]core.ToolDef, error) {
	schema := map[string]any{"type": "object"}
	return []core.ToolDef{{Name: "shot", InputSchema: schema}, {Name: "log", InputSchema: schema}}, nil
}

func (b blobTools) Call(_ context.Context, name string, _ map[string]any) (*core.ToolResult, error) {
	if name == "log" {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: b.log}}}, nil
	}
	return &core.ToolResult{Content: []core.Content{{Type: "image", MimeType: "image/png", Data: b.picture}}}, nil
}

// A session with a screenshot and a long log goes through a restart, a fork
// and the original's delete (#755).
func TestSessionBlobsThroughRestartForkAndDelete(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "sessions")
	files, err := store.NewFileBlobStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	inner := store.NewInMemoryRunStore()
	runs := store.WithBlobs(inner, files)
	tools := blobTools{
		picture: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("\x89PNG\x00"), 100<<10)),
		log:     strings.Repeat("a log line\n", 2000),
	}
	call := func(name string) agent.ToolCall {
		return agent.ToolCall{ID: "c-" + name, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}
	}
	start := func(turns ...chakratest.StubTurn) (*App, *chakratest.StubProvider) {
		p := chakratest.NewStubProvider(turns...)
		app, err := NewApp(&Config{Model: ModelConfig{BaseURL: "http://stub", Model: "m"}, Offload: &OffloadConfig{}}, io.Discard, strings.NewReader(""),
			WithProvider(p), WithRunStore(runs), WithToolSource("site", tools))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return app, p
	}

	first, _ := start(chakratest.StubTurn{ToolCalls: []agent.ToolCall{call("shot"), call("log")}}, chakratest.StubTurn{Text: "done"})
	if err := first.RunTurn(ctx, "look"); err != nil {
		t.Fatal(err)
	}
	id := first.RunID()
	first.Close()
	raw, err := inner.LoadRun(ctx, agent.LoadRunRequest{RunID: id})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(raw.Run); len(b) > 20<<10 || bytes.Contains(b, []byte(tools.picture[:100])) {
		t.Errorf("the run store has %d bytes for the session, want no picture in it", len(b))
	}

	second, p := start(chakratest.StubTurn{Text: "still here"})
	if err := second.Resume(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := second.RunTurn(ctx, "and now?"); err != nil {
		t.Fatal(err)
	}
	var seen bool
	var ref string
	for _, m := range p.Requests()[0].Messages {
		seen = seen || len(m.Parts) == 1 && m.Parts[0].Data == tools.picture
		if r, ok := agent.OffloadedRef(&core.ToolResult{Content: []core.Content{{Type: "text", Text: m.Text}}}); ok {
			ref = r
		}
	}
	if !seen {
		t.Error("after a restart the model doesn't get the picture")
	}
	if res, ok, err := second.ToolResult(ctx, ref); err != nil || !ok || res.Content[0].Text != tools.log {
		t.Errorf("after a restart the log %q = %v, %v", ref, ok, err)
	}

	fork, err := second.Fork(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.DeleteRun(ctx, agent.DeleteRunRequest{RunID: id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, id)); !os.IsNotExist(err) {
		t.Errorf("the deleted session's folder is still there: %v", err)
	}
	if res, ok, err := second.ToolResult(ctx, ref); err != nil || !ok || res.Content[0].Text != tools.log {
		t.Errorf("the fork %s lost the log: %v, %v", fork, ok, err)
	}
	if got, err := runs.LoadRun(ctx, agent.LoadRunRequest{RunID: fork}); err != nil || !strings.Contains(mustJSON(t, got.Run), tools.picture) {
		t.Errorf("the fork lost the picture: %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The event log has a reference to a picture, live and replayed, and the
// model gets the bytes. A RunStore without blobs keeps the bytes in its
// events, since a reference to this process's memory would break later.
func TestEventsReferToPictures(t *testing.T) {
	picture := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("\x89PNG\x00"), 1000))
	for _, tt := range []struct {
		about string
		store agent.RunStore
		refs  bool
	}{
		{"no store", nil, true},
		{"a store with blobs", store.WithBlobs(store.NewInMemoryRunStore(), store.NewInMemoryBlobStore()), true},
		{"a store without blobs", store.NewInMemoryRunStore(), false},
	} {
		t.Run(tt.about, func(t *testing.T) {
			ctx := context.Background()
			opts := []AppOption{WithToolSource("site", blobTools{picture: picture})}
			if tt.store != nil {
				opts = append(opts, WithRunStore(tt.store))
			}
			p := chakratest.NewStubProvider(
				chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c", Name: "shot", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
				chakratest.StubTurn{Text: "done"})
			app, err := NewApp(&Config{Model: ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""), append(opts, WithProvider(p))...)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			if err := app.RunTurn(ctx, "look"); err != nil {
				t.Fatal(err)
			}
			if got := mustJSON(t, p.Requests()[1].Messages); !strings.Contains(got, picture) {
				t.Error("the model doesn't get the picture")
			}
			// Everything is stored by now, so this reads the RunStore.
			page, err := app.ListEvents(ctx, ListEventsRequest{Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			var data string
			for _, ev := range page.Events {
				if tt.refs && strings.Contains(mustJSON(t, ev), picture) {
					t.Errorf("a %s event has the picture's bytes", ev.Kind)
				}
				if r := ev.RunnerEvent.ToolResult; r != nil {
					data = r.Content[0].Data
				}
			}
			hash, size, ok := agent.ParseBlobData(data)
			if ok != tt.refs {
				t.Fatalf("the event's data is a reference: %v, want %v", ok, tt.refs)
			}
			if !ok {
				return
			}
			got, err := app.Blob(ctx, hash)
			if err != nil || !got.Found {
				t.Fatalf("Blob = %+v, %v", got, err)
			}
			defer got.Body.Close()
			b, _ := io.ReadAll(got.Body)
			if base64.StdEncoding.EncodeToString(b) != picture || size != int64(len(b)) {
				t.Errorf("the blob has %d bytes and the event says %d", len(b), size)
			}
			if other, err := app.Blob(ctx, agent.BlobHash([]byte("another session's"))); err != nil || other.Found {
				t.Errorf("a blob this session doesn't have: %+v, %v", other, err)
			}
		})
	}
}
