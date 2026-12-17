package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A server that reads the request and closes the connection without an
// answer gives Go's client a plain EOF, as llama-server did (#537). The
// error says which connection the request went out on.
func TestATransportErrorNamesTheConnectionItWentOutOn(t *testing.T) {
	recordWaits(t)
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if n.Add(1) == 2 {
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			c.Close()
			return
		}
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	client := srv.Client()
	send := func() error {
		resp, err := sendWithRetry(context.Background(), client, func() (*http.Request, error) {
			return http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("{}"))
		})
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		return err
	}

	if err := send(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	err := send()
	if err == nil || !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "(reused connection, idle ") {
		t.Errorf("err %v; want an EOF that names the reused connection and its idle time", err)
	}

	if err != nil && !TransportErrorText("agent: turn failed: "+err.Error()) {
		t.Errorf("TransportErrorText misses %q", err)
	}

	client.CloseIdleConnections()
	n.Store(1)
	err = send()
	if err == nil || !strings.HasSuffix(err.Error(), "(new connection)") {
		t.Errorf("err %v; want an EOF that names a new connection", err)
	}
	if err != nil && !TransportErrorText(err.Error()) {
		t.Errorf("TransportErrorText misses %q", err)
	}
	if TransportErrorText(`openai: status 500: {"error":"boom"}`) {
		t.Error("TransportErrorText matched a status error")
	}
}
