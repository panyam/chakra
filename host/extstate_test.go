package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
)

// stateExt keeps a note: its first word in the label, all of it in a blob.
type stateExt struct {
	BaseExtension
	state *RunState
	note  string
	// midTurn is what Update returned when the turn called it.
	midTurn error
}

func (*stateExt) Name() string              { return "note" }
func (e *stateExt) UseRunState(s *RunState) { e.state = s }
func (e *stateExt) TurnEndHooks() []agent.TurnEndHook {
	return []agent.TurnEndHook{func(ctx context.Context, _ agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
		e.midTurn = e.save(ctx, "written mid-turn")
		return agent.TurnEndVerdict{}, nil
	}}
}

func (e *stateExt) save(ctx context.Context, note string) error {
	return e.state.Update(ctx, func(b agent.RunBlobs) (string, error) {
		resp, err := b.Store.PutBlob(ctx, agent.PutBlobRequest{RunID: b.RunID, Body: strings.NewReader(note)})
		e.note = note
		return resp.Hash, err
	})
}

func (e *stateExt) RestoreRun(run agent.Run) {
	e.note = ""
	hash := e.state.Value(run)
	if hash == "" {
		return
	}
	b := e.state.Blobs(context.Background())
	resp, err := b.Store.GetBlob(context.Background(), agent.GetBlobRequest{RunID: b.RunID, Hash: hash})
	if err != nil || !resp.Found {
		e.note = "missing"
		return
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	e.note = string(text)
}

func stateApp(t *testing.T, st agent.RunStore) (*App, *stateExt) {
	t.Helper()
	ext := &stateExt{}
	opts := []AppOption{WithExtension(ext), WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"}, chakratest.StubTurn{Text: "hi"}))}
	if st != nil {
		opts = append(opts, WithRunStore(st))
	}
	app, err := NewApp(&Config{Model: ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}}, io.Discard, strings.NewReader(""), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app, ext
}

func TestExtensionStateComesBackWithItsRun(t *testing.T) {
	ctx := context.Background()
	st := store.WithBlobs(store.NewInMemoryRunStore(), store.NewInMemoryBlobStore())
	app, ext := stateApp(t, st)
	// Saved before the first turn, so there is no run yet.
	if err := ext.save(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	original := app.RunID()
	if original == "" {
		t.Fatal("saving made no run")
	}
	if err := app.RunTurn(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(ext.midTurn, ErrTurnRunning) || ext.note != "first" {
		t.Errorf("Update during a turn = %v with note %q, want ErrTurnRunning and no change", ext.midTurn, ext.note)
	}
	whole, err := app.Fork(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := ext.save(ctx, "the fork's own"); err != nil {
		t.Fatal(err)
	}
	if err := app.Resume(ctx, original); err != nil {
		t.Fatal(err)
	}
	rewound, err := app.Fork(ctx, "", 1)
	if err != nil {
		t.Fatal(err)
	}

	again, got := stateApp(t, st)
	for _, tc := range []struct{ run, want string }{{original, "first"}, {whole, "the fork's own"}, {rewound, "first"}} {
		if err := again.Resume(ctx, tc.run); err != nil {
			t.Fatal(err)
		}
		if got.note != tc.want {
			t.Errorf("run %s has note %q, want %q", tc.run, got.note, tc.want)
		}
	}
	if err := again.AttachRun(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	if got.note != "" {
		t.Errorf("a new session has another one's note %q", got.note)
	}
}

func TestExtensionStateWorksWithoutAStore(t *testing.T) {
	app, ext := stateApp(t, nil)
	if err := ext.save(context.Background(), "kept"); err != nil {
		t.Fatal(err)
	}
	b := ext.state.Blobs(context.Background())
	resp, err := b.Store.GetBlob(context.Background(), agent.GetBlobRequest{RunID: b.RunID, Hash: agent.BlobHash([]byte("kept"))})
	if err != nil || !resp.Found || app.RunID() != "" {
		t.Errorf("blob found = %v, err = %v, run = %q; want it in memory and no run", resp.Found, err, app.RunID())
	}
}
