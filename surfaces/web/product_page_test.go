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

func noApp(context.Context, SessionSpec) (*host.App, error) {
	return nil, errors.New("no session is built here")
}

func pageServer(t *testing.T, opts ...Option) *httptest.Server {
	t.Helper()
	mgr := NewSessionManager(func(ctx context.Context) (*host.App, error) { return noApp(ctx, SessionSpec{}) })
	t.Cleanup(mgr.CloseAll)
	srv := httptest.NewServer(HandlerWithSessions(mgr, opts...))
	t.Cleanup(srv.Close)
	return srv
}

func TestProductPageIsTheShellMarkedWithItsProduct(t *testing.T) {
	srv := pageServer(t, WithProduct(Product{Name: "coding", Path: "/code/", Build: noApp}))
	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("/code/"); code != 200 || !strings.Contains(body, `data-product="coding"`) || !strings.Contains(body, `id="page-spec"`) {
		t.Errorf("/code/ = %d, want the shell marked coding", code)
	}
	if _, body := get("/chat/sessions"); strings.Contains(body, "data-product") {
		t.Error("the chat page is marked with a product")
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
		t.Errorf("/code/ without a coding product = %d, want 404", resp.StatusCode)
	}
}

// Each product has a list page and a page per session, and a session opens
// under its own product only (#728).
func TestEachProductHasAListAndAPagePerSession(t *testing.T) {
	two := pageServer(t,
		WithProduct(Product{Name: "coding", Path: "/code/", Build: noApp}),
		WithProduct(Product{Name: "element", Build: noApp}))
	one := pageServer(t)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, tc := range []struct {
		name string
		srv  *httptest.Server
		path string
		to   string   // the redirect, or "" for a page
		has  []string // what the page says about itself
	}{
		{"home lists the products", two, "/", "", []string{`data-page="home"`}},
		{"home with one product is its list", one, "/", "/chat/sessions", nil},
		{"home keeps the layout", one, "/?layout=mobile", "/chat/sessions?layout=mobile", nil},
		{"chat's list", two, "/chat/sessions", "", []string{`data-page="list"`, `data-base="/chat/"`}},
		{"coding's list", two, "/code/sessions", "", []string{`data-page="list"`, `data-base="/code/"`, `data-product="coding"`}},
		{"a product's root is its list", two, "/code/", "/code/sessions", nil},
		{"a chat session", two, "/chat/sessions/1a2b", "", []string{`data-page="session"`, `data-session-id="1a2b"`, `href="/chat/sessions"`}},
		{"a coding session", two, "/code/sessions/coding-1", "", []string{`data-session-id="coding-1"`, `data-product="coding"`, `href="/code/sessions"`}},
		{"a session's back link keeps the layout", two, "/code/sessions/coding-1?layout=mobile", "", []string{`href="/code/sessions?layout=mobile"`}},
		{"a coding session under chat", two, "/chat/sessions/coding-1?layout=mobile", "/code/sessions/coding-1?layout=mobile", nil},
		{"a chat session under coding", two, "/code/sessions/default", "/chat/sessions/default", nil},
		{"a session of a product with no pages", two, "/code/sessions/element-1", "/chat/sessions/element-1", nil},
		{"which chat shows", two, "/chat/sessions/element-1", "", []string{`data-session-id="element-1"`}},
		{"an id can't add markup", two, "/chat/sessions/%22%3E%3Cscript%3E", "", []string{`data-session-id="&#34;&gt;&lt;script&gt;"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := noFollow.Get(tc.srv.URL + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if tc.to != "" {
				if got := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || got != tc.to {
					t.Errorf("status %d to %q, want 302 to %q", resp.StatusCode, got, tc.to)
				}
				return
			}
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d, want 200", resp.StatusCode)
			}
			for _, want := range tc.has {
				if !strings.Contains(string(b), want) {
					t.Errorf("the page has no %s", want)
				}
			}
		})
	}
	for _, path := range []string{"/elsewhere", "/sessions", "/chat/elsewhere", "/chat/sessions/a/b"} {
		resp, err := http.Get(two.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s = %d, want 404", path, resp.StatusCode)
		}
	}
}
