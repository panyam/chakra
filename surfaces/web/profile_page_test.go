package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/panyam/chakra/host"
)

func noApp(context.Context, string) (*host.App, error) {
	return nil, errors.New("no session is built here")
}

func pageServer(t *testing.T, opts ...Option) *httptest.Server {
	t.Helper()
	mgr := NewSessionManager(func(ctx context.Context) (*host.App, error) { return noApp(ctx, "") })
	t.Cleanup(mgr.CloseAll)
	srv := httptest.NewServer(HandlerWithSessions(mgr, opts...))
	t.Cleanup(srv.Close)
	return srv
}

func TestProfilePageIsTheShellMarkedWithItsProfile(t *testing.T) {
	srv := pageServer(t, WithProfile(Profile{Name: "coding", Path: "/code/", Build: noApp}))
	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("/code/"); code != 200 || !strings.Contains(body, `data-profile="coding"`) || !strings.Contains(body, `id="page-spec"`) {
		t.Errorf("/code/ = %d, want the shell marked coding", code)
	}
	if _, body := get("/"); strings.Contains(body, "data-profile") {
		t.Error("the chat page is marked with a profile")
	}
	if code, _ := get("/code/elsewhere"); code != 404 {
		t.Errorf("/code/elsewhere = %d, want 404", code)
	}

	plain := pageServer(t)
	resp, err := http.Get(plain.URL + "/code/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("/code/ without a coding profile = %d, want 404", resp.StatusCode)
	}
}
