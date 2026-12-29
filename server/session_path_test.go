package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
)

// Every session has a page of its own under its product's path (#728).
func TestSessionPathIsTheSessionsOwnPage(t *testing.T) {
	mgr := NewSessionManager(nil)
	t.Cleanup(mgr.CloseAll)
	svc := NewHostServiceWithSessions(mgr,
		WithProfile(Profile{Name: "coding", Path: "/code/"}),
		WithProfile(Profile{Name: "bare", Path: "/bare"}),
		WithProfile(Profile{Name: "element"}))
	for id, want := range map[string]string{
		"default":     "/chat/sessions/default",
		"1a2b":        "/chat/sessions/1a2b",
		"coding-1a2b": "/code/sessions/coding-1a2b",
		"bare-1":      "/bare/sessions/bare-1",
		"element-1":   "",
		"unknown-1":   "",
		"a/../b?c":    "/chat/sessions/a%2F..%2Fb%3Fc",
	} {
		if got := svc.SessionPath(id); got != want {
			t.Errorf("SessionPath(%q) = %q, want %q", id, got, want)
		}
		if got := svc.sessionProto(SessionInfo{ID: id}).GetPath(); got != want {
			t.Errorf("Session.path of %q = %q, want %q", id, got, want)
		}
	}
	resp, err := svc.ListProfiles(context.Background(), connect.NewRequest(&webv1.ListProfilesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if chat := resp.Msg.GetProfiles()[0]; chat.GetName() != "chat" || chat.GetPath() != ChatPath || chat.GetTitle() != "Chat" {
		t.Errorf("the chat profile is %v, want it at %s, titled Chat", chat, ChatPath)
	}
}
