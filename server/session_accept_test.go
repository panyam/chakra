package server

import (
	"context"
	"errors"
	"testing"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
)

func TestSessionManagerAcceptTitlesTheSessionAndSpotsAResend(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	mgr := NewSessionManagerWithStore(persistedFactory(t, st), st)
	id, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	req := SubmitRequest{SessionID: id, Input: "plan a trip", Options: host.TurnOptions{ClientMessageID: "m1"}}
	if res, err := mgr.Accept(ctx, req); err != nil || res.Resent {
		t.Fatalf("first Accept = %+v, %v", res, err)
	}
	if info, _ := mgr.Info(ctx, id); info.Title != "plan a trip" {
		t.Errorf("title = %q, want the first message", info.Title)
	}
	if res, err := mgr.Accept(ctx, req); err != nil || !res.Resent {
		t.Fatalf("second Accept = %+v, %v; want Resent", res, err)
	}
	req.Input = "something else"
	if _, err := mgr.Accept(ctx, req); !errors.Is(err, host.ErrClientMessageIDReused) {
		t.Fatalf("err = %v, want ErrClientMessageIDReused", err)
	}
	if _, err := mgr.Accept(ctx, SubmitRequest{SessionID: "nope", Input: "hi"}); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("unknown session: err = %v", err)
	}
	mgr.CloseAll()
}
