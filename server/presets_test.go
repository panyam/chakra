package server

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/store"
)

// A session keeps the preset it was created with, for its list entry and for
// its rebuild after a restart. So does a session of a product (#811).
func TestASessionKeepsItsPresetAcrossARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	serve := func() (*HostService, *SessionManager, *[]SessionSpec) {
		var built []SessionSpec
		build := func(_ context.Context, spec SessionSpec) (*host.App, error) {
			built = append(built, spec)
			return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""),
				host.WithRunStore(st), host.WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})))
		}
		mgr := NewSessionManagerFor(build, st)
		svc := NewHostServiceWithSessions(mgr, WithProduct(Product{Name: "coding", Build: build}), WithPresets(Presets{
			List: func() []Preset { return []Preset{{Name: "reviewer", Description: "Can't edit"}} },
			Check: func(p string) error {
				if p != "reviewer" {
					return errors.New("no preset " + p)
				}
				return nil
			},
		}))
		return svc, mgr, &built
	}
	svc, mgr, _ := serve()

	lp, err := svc.ListProducts(ctx, connect.NewRequest(&webv1.ListProductsRequest{}))
	if err != nil || len(lp.Msg.GetPresets()) != 1 || lp.Msg.GetPresets()[0].GetDescription() != "Can't edit" {
		t.Fatalf("ListProducts = %v, %v", lp, err)
	}
	want := map[string]string{}
	for _, req := range []*webv1.CreateSessionRequest{{Preset: &webv1.Preset{Name: "reviewer"}}, {Product: "coding", Preset: &webv1.Preset{Name: "reviewer"}}, {}} {
		resp, err := svc.CreateSession(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		want[resp.Msg.GetSessionId()] = req.GetPreset().GetName()
	}
	if _, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Preset: &webv1.Preset{Description: "no name"}})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a preset with no name: %v, want InvalidArgument", err)
	}
	if _, err := svc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Preset: &webv1.Preset{Name: "nope"}})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an unknown preset gave %v, want InvalidArgument", err)
	}
	mgr.CloseAll()

	svc, mgr, built := serve()
	defer mgr.CloseAll()
	ls, err := svc.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ls.Msg.GetSessions() {
		if p, ok := want[s.GetSessionId()]; ok && s.GetPreset().GetName() != p {
			t.Errorf("%s is listed with preset %q, want %q", s.GetSessionId(), s.GetPreset().GetName(), p)
		}
	}
	for id := range want {
		if _, ok := mgr.Get(ctx, id); !ok {
			t.Fatalf("session %s didn't come back", id)
		}
	}
	if len(*built) != len(want) {
		t.Fatalf("rebuilt %d sessions, want %d", len(*built), len(want))
	}
	for _, s := range *built {
		if s.Preset != want[s.ID] {
			t.Errorf("%s was rebuilt with preset %q, want %q", s.ID, s.Preset, want[s.ID])
		}
		if len(s.Labels) != 0 {
			t.Errorf("the preset leaked into the caller's labels: %v", s.Labels)
		}
	}
}

func TestAServerWithNoPresetsRefusesOne(t *testing.T) {
	mgr := NewSessionManager(func(context.Context) (*host.App, error) { return nil, errors.New("built") })
	_, err := NewHostServiceWithSessions(mgr).CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{Preset: &webv1.Preset{Name: "coding"}}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("err = %v, want InvalidArgument", err)
	}
}
