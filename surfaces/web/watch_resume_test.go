package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	webv1 "github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/surfaces/web/gen/go/chakra/web/v1/webv1connect"
)

// watchFrames runs one Watch from cursor until the window ends it, and
// returns each kinded frame as "kind cursor".
func watchFrames(t *testing.T, client webv1connect.HostServiceClient, cursor string) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := client.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{ResumeCursor: cursor}))
	if err != nil {
		return nil, err
	}
	var out []string
	for stream.Receive() {
		f := stream.Msg()
		if f.GetKind() == "" {
			continue
		}
		var ev struct{ Cursor string }
		if err := json.Unmarshal(f.GetPayload(), &ev); err != nil {
			t.Fatalf("frame payload: %v", err)
		}
		out = append(out, f.GetKind()+" "+ev.Cursor)
	}
	return out, stream.Err()
}

func serveApp(t *testing.T, app *host.App) webv1connect.HostServiceClient {
	t.Helper()
	mgr := NewSessionManager(nil)
	mgr.SetDefault(app)
	srv := httptest.NewServer(HandlerWithSessions(mgr, WithWatchWindow(200*time.Millisecond)))
	t.Cleanup(srv.Close)
	return webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
}

// A browser saw the first turn end, then the host restarted. Watch with that
// frame's cursor sends the second turn's persisted events, and nothing from
// the first turn again.
func TestWatchResumesFromACursorAfterARestart(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemoryRunStore()
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"}}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "first"}, chakratest.StubTurn{Text: "second"})
	first, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(stub), host.WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"a", "b"} {
		if err := first.RunTurn(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	before, err := watchFrames(t, serveApp(t, first), "")
	if err != nil {
		t.Fatal(err)
	}
	runID := first.RunID()
	first.Close()
	i := slices.IndexFunc(before, func(f string) bool { return strings.HasPrefix(f, string(host.HostTurnDone)+" ") })
	if i < 0 {
		t.Fatalf("no turn-done in %v", before)
	}
	var want []string
	for _, f := range before[i+1:] {
		switch strings.Fields(f)[0] {
		case string(host.HostUserInput), string(host.HostRunnerEvent), string(host.HostTurnDone):
			want = append(want, f)
		}
	}

	second, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider()), host.WithRunStore(st))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	if err := second.AttachRun(ctx, runID); err != nil {
		t.Fatal(err)
	}
	client := serveApp(t, second)
	got, err := watchFrames(t, client, strings.Fields(before[i])[1])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Watch after the restart\n got %v\nwant %v", got, want)
	}

	_, err = watchFrames(t, client, "1:another-run")
	if connect.CodeOf(err) != connect.CodeOutOfRange {
		t.Fatalf("Watch from another run's cursor error = %v, want OUT_OF_RANGE", err)
	}
}
