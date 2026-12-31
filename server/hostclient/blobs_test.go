package hostclient_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

type onePicture string

func (onePicture) Tools(context.Context) ([]core.ToolDef, error) {
	return []core.ToolDef{{Name: "shot", InputSchema: map[string]any{"type": "object"}}}, nil
}

func (p onePicture) Call(context.Context, string, map[string]any) (*core.ToolResult, error) {
	return &core.ToolResult{Content: []core.Content{{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte(p))}}}, nil
}

// blobServer serves two sessions, "a" and "b", that each took a picture of
// their own, behind an access token.
func blobServer(t *testing.T) (base string, hash, session map[string]string) {
	t.Helper()
	ctx := context.Background()
	mgr := server.NewSessionManager(nil)
	hash, session = map[string]string{}, map[string]string{}
	for _, id := range []string{"a", "b"} {
		call := agent.ToolCall{ID: "c", Name: "shot", Args: core.NewRawJSON(json.RawMessage(`{}`))}
		app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""),
			host.WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{ToolCalls: []agent.ToolCall{call}}, chakratest.StubTurn{Text: "done"})),
			host.WithToolSource("site", onePicture("picture of "+id)))
		if err != nil {
			t.Fatal(err)
		}
		if err := app.RunTurn(ctx, "look"); err != nil {
			t.Fatal(err)
		}
		if session[id], err = mgr.Adopt(ctx, app); err != nil {
			t.Fatal(err)
		}
		hash[id] = agent.BlobHash([]byte("picture of " + id))
	}
	srv := httptest.NewServer(server.Guard(server.HandlerWithSessions(mgr), server.GuardOptions{Token: "s3cret"}))
	t.Cleanup(func() { srv.Close(); mgr.CloseAll() })
	return srv.URL, hash, session
}

func TestBlob(t *testing.T) {
	ctx := context.Background()
	base, hash, session := blobServer(t)
	c := hostclient.New(base, hostclient.Options{Token: "s3cret"})

	page, err := c.Session(session["a"]).ListEvents(ctx, hostclient.ListOptions{Kinds: []string{"tool-end"}})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("events = %+v, %v", page, err)
	}
	got, size, ok := agent.ParseBlobData(page.Events[0].RunnerEvent.ToolResult.Content[0].Data)
	if !ok || got != hash["a"] || size != int64(len("picture of a")) {
		t.Errorf("the event refers to %s, %d bytes, %v", got, size, ok)
	}
	body, err := c.Session(session["a"]).Blob(ctx, hash["a"])
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if b, _ := io.ReadAll(body); string(b) != "picture of a" {
		t.Errorf("blob = %q", b)
	}
	if _, err := c.Session(session["a"]).Blob(ctx, hash["b"]); !errors.Is(err, hostclient.ErrNoBlob) {
		t.Errorf("another session's picture: %v", err)
	}
	if _, err := hostclient.New(base, hostclient.Options{}).Session(session["a"]).Blob(ctx, hash["a"]); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("without the token: %v", err)
	}
}

func TestBlobHeaders(t *testing.T) {
	base, hash, session := blobServer(t)
	a := hostclient.New(base, hostclient.Options{}).Session(session["a"])
	get := func(url string, header ...string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("X-Agentweb-Token", "s3cret")
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	for _, tt := range []struct{ kind, want, download string }{
		{"image/png", "image/png", ""},
		{"image/svg+xml", "image/svg+xml", ".svg\""},
		{"text/html", "text/html", ".html\""},
		{"", "application/octet-stream", "attachment"},
		{"no type\r\nX: y", "application/octet-stream", "attachment"},
	} {
		r := get(a.BlobURL(hash["a"], tt.kind))
		how := r.Header.Get("Content-Disposition")
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != tt.want || (how != "") != (tt.download != "") || !strings.Contains(how, tt.download) {
			t.Errorf("type %q: %s, %q, disposition %q", tt.kind, r.Status, r.Header.Get("Content-Type"), how)
		}
		if r.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(r.Header.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("type %q: headers = %v", tt.kind, r.Header)
		}
	}
	url := a.BlobURL(hash["a"], "image/png")
	first := get(url)
	if cc := first.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "private") {
		t.Errorf("Cache-Control = %q", cc)
	}
	if r := get(url, "If-None-Match", first.Header.Get("ETag")); r.StatusCode != http.StatusNotModified {
		t.Errorf("a second load = %s, want 304", r.Status)
	}
	if r := get(url, "Range", "bytes=0-6"); r.StatusCode != http.StatusPartialContent {
		t.Errorf("a range = %s, want 206", r.Status)
	} else if b, _ := io.ReadAll(r.Body); string(b) != "picture" {
		t.Errorf("the range = %q", b)
	}
	if r := get(url, "Origin", "https://elsewhere.example"); r.StatusCode != http.StatusForbidden {
		t.Errorf("from another site = %s, want 403", r.Status)
	}
	if r := get(a.BlobURL("nope", "image/png")); r.StatusCode != http.StatusBadRequest {
		t.Errorf("a malformed hash = %s, want 400", r.Status)
	}
	if r := get(hostclient.New(base, hostclient.Options{}).Session("nobody").BlobURL(hash["a"], "")); r.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown session = %s, want 404", r.Status)
	}
}
