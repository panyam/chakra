package server

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/store"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func updateSession(ctx context.Context, c webv1connect.HostServiceClient, id string, s *webv1.Session, mask ...string) (*webv1.Session, error) {
	req := &webv1.UpdateSessionRequest{SessionId: id, Session: s}
	if mask != nil {
		req.UpdateMask = &fieldmaskpb.FieldMask{Paths: mask}
	}
	res, err := c.UpdateSession(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetSession(), nil
}

func TestUpdateSessionChangesTheTitle(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	srv := identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st))
	alice, bob := userClient(srv, "alice"), userClient(srv, "bob")
	id := mustCreate(t, ctx, alice)

	got, err := updateSession(ctx, alice, id, &webv1.Session{Title: "  Lisbon trip ", Owner: "bob"}, "title")
	if err != nil {
		t.Fatal(err)
	}
	if got.GetTitle() != "Lisbon trip" || got.GetOwner() != "alice" || got.GetSessionId() != id {
		t.Errorf("reply = %v, want the new title on alice's session", got)
	}
	if _, err := alice.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{SessionId: id, Input: "hello"})); err != nil {
		t.Fatal(err)
	}
	restarted := userClient(identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st)), "alice")
	for name, c := range map[string]webv1connect.HostServiceClient{"the same server": alice, "a restarted server": restarted} {
		if title := find(listSessions(t, ctx, c), id).GetTitle(); title != "Lisbon trip" {
			t.Errorf("on %s the list says %q", name, title)
		}
	}

	if _, err := updateSession(ctx, bob, id, &webv1.Session{Title: "mine"}, "title"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("bob's update of alice's session = %v, want PermissionDenied", err)
	}
	if got, err := updateSession(ctx, alice, id, nil, "title"); err != nil || got.GetTitle() != "" {
		t.Errorf("clearing the title = %v, %v", got, err)
	}
}

func TestUpdateSessionRefusesWhatItCannotChange(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	c := userClient(identityServer(t, NewSessionManagerWithStore(persistedFactory(t, st), st)), "alice")
	id := mustCreate(t, ctx, c)
	if _, err := updateSession(ctx, c, id, &webv1.Session{Title: "kept"}, "title"); err != nil {
		t.Fatal(err)
	}
	long := &webv1.Session{Title: strings.Repeat("é", maxTitleRunes+1)}
	for name, tc := range map[string]struct {
		id   string
		s    *webv1.Session
		mask []string
		want connect.Code
	}{
		"no mask":               {id, &webv1.Session{Title: "x"}, nil, connect.CodeInvalidArgument},
		"the owner":             {id, &webv1.Session{Title: "x", Owner: "bob"}, []string{"title", "owner"}, connect.CodeInvalidArgument},
		"an unknown field":      {id, &webv1.Session{Title: "x"}, []string{"nope"}, connect.CodeInvalidArgument},
		"a long title":          {id, long, []string{"title"}, connect.CodeInvalidArgument},
		"two lines":             {id, &webv1.Session{Title: "a\nb"}, []string{"title"}, connect.CodeInvalidArgument},
		"a terminal sequence":   {id, &webv1.Session{Title: "a\x1b[2Jb"}, []string{"title"}, connect.CodeInvalidArgument},
		"an unknown session":    {"nope", &webv1.Session{Title: "x"}, []string{"title"}, connect.CodeNotFound},
		"no session, signed in": {"", &webv1.Session{Title: "x"}, []string{"title"}, connect.CodeNotFound},
	} {
		if _, err := updateSession(ctx, c, tc.id, tc.s, tc.mask...); connect.CodeOf(err) != tc.want {
			t.Errorf("%s = %v, want %v", name, err, tc.want)
		}
	}
	if title := find(listSessions(t, ctx, c), id).GetTitle(); title != "kept" {
		t.Errorf("after the refused updates the title is %q, want kept", title)
	}
	if _, err := updateSession(ctx, c, id, &webv1.Session{Title: strings.Repeat("é", maxTitleRunes)}, "title"); err != nil {
		t.Errorf("a title of the longest size: %v", err)
	}
}
