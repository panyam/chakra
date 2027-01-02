package server

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/store"
)

// recordingProduct builds coding-model Apps over store and records the ids
// it built and closed.
type recordingProduct struct {
	mu            sync.Mutex
	built, closed []string
}

func (r *recordingProduct) product(st agent.RunStore) Product {
	return Product{
		Name: "coding",
		Path: "/code/",
		Build: func(_ context.Context, spec SessionSpec) (*host.App, error) {
			id := spec.ID
			r.mu.Lock()
			r.built = append(r.built, id)
			r.mu.Unlock()
			opts := []host.AppOption{host.WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"}))}
			if st != nil {
				opts = append(opts, host.WithRunStore(st))
			}
			return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "coding-model"}}, io.Discard, strings.NewReader(""), opts...)
		},
		Close: func(id string) {
			r.mu.Lock()
			r.closed = append(r.closed, id)
			r.mu.Unlock()
		},
	}
}

// A coding session on a server with a session store survives a restart as a
// coding session, rebuilt by its product under the same id (#244).
func TestProductSessionSurvivesRestartAsItsOwnKind(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	rec := &recordingProduct{}

	mgr1 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	NewHostServiceWithSessions(mgr1, WithProduct(rec.product(st)))
	id, err := mgr1.CreateProduct(ctx, "coding")
	if err != nil {
		t.Fatalf("CreateProduct with a store: %v", err)
	}
	if productOf(id) != "coding" {
		t.Errorf("id %q doesn't name its product", id)
	}
	app, _ := mgr1.Get(ctx, id)
	if err := app.RunTurn(ctx, "remember 42"); err != nil {
		t.Fatal(err)
	}
	mgr1.CloseAll()
	if len(rec.closed) != 0 {
		t.Errorf("closed %v on shutdown, though the store can resume them", rec.closed)
	}

	mgr2 := NewSessionManagerWithStore(persistedFactory(t, st), st)
	NewHostServiceWithSessions(mgr2, WithProduct(rec.product(st)))
	t.Cleanup(mgr2.CloseAll)
	again, ok := mgr2.Get(ctx, id)
	if !ok {
		t.Fatal("the coding session didn't come back after a restart")
	}
	if again.ModelLabel() != "coding-model" {
		t.Errorf("rehydrated as %q, want the coding product's App", again.ModelLabel())
	}
	if !slices.Equal(rec.built, []string{id, id}) {
		t.Errorf("built %v, want the same id at create and at resume", rec.built)
	}
	res, err := again.Dispatch(ctx, "/history")
	if err != nil || len(res.Messages) == 0 || res.Messages[0].Text != "remember 42" {
		t.Errorf("history after restart = %+v, %v", res, err)
	}
}

func TestListSessionsNamesEachSessionsKind(t *testing.T) {
	rec := &recordingProduct{}
	_, client := productServer(t, WithProduct(rec.product(nil)))
	ctx := context.Background()
	code, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Product: "coding"}))
	if err != nil {
		t.Fatal(err)
	}
	chat, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	list, err := client.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range list.Msg.GetSessions() {
		got[s.GetSessionId()] = s.GetProduct() + " at " + s.GetPath()
	}
	want := map[string]string{
		code.Msg.GetSessionId(): "coding at /code/sessions/" + code.Msg.GetSessionId(),
		chat.Msg.GetSessionId(): " at /chat/sessions/" + chat.Msg.GetSessionId(),
		DefaultSessionID:        " at /chat/sessions/default",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("session %s: %q, want %q (all: %v)", id, got[id], w, got)
		}
	}
	if len(list.Msg.GetSessions()) != len(want) {
		t.Errorf("sessions = %v, want %d of them", got, len(want))
	}
}

// Without a store a closed session can't come back, so its product removes
// what it left on disk, on CloseSession and on shutdown.
func TestClosingAProductSessionCleansUpWithoutAStore(t *testing.T) {
	ctx := context.Background()
	rec := &recordingProduct{}
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return modelApp(t, "chat-model"), nil })
	NewHostServiceWithSessions(mgr, WithProduct(rec.product(nil)))
	a, err := mgr.CreateProduct(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreateProduct(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	chat, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Close(a)
	mgr.Close(chat)
	if !slices.Equal(rec.closed, []string{a}) {
		t.Errorf("after closing %s and a chat session, cleaned %v", a, rec.closed)
	}
	mgr.CloseAll()
	if !slices.Equal(rec.closed, []string{a, b}) {
		t.Errorf("after shutdown, cleaned %v, want %v", rec.closed, []string{a, b})
	}
}

func TestProductNameCantHoldADash(t *testing.T) {
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(error).Error(), "dash") {
			t.Errorf("recover() = %v, want a refusal naming the dash", r)
		}
	}()
	NewHostServiceWithSessions(NewSessionManager(nil), WithProduct(Product{Name: "code-review"}))
}
