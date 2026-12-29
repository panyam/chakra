package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/server/internal/wire"
	"google.golang.org/protobuf/types/known/structpb"
)

// confirmed is the form a plain approval asks for, filled in with yes.
var confirmed = &structpb.Struct{Fields: map[string]*structpb.Value{"confirm": structpb.NewBoolValue(true)}}

// TestMain checks every event that any test here sends. wire's own tests fill
// the fields each kind is known to set, and this finds a kind that the host
// gives a field nobody listed.
func TestMain(m *testing.M) {
	var mu sync.Mutex
	diffs := map[host.HostEventKind]string{}
	encodeEvent = func(ev host.HostEvent) *webv1.Frame {
		f := wire.EventToProto(ev)
		if d := wire.Diff(wire.EventFromProto(f), ev); d != "" {
			mu.Lock()
			diffs[ev.Kind] = d
			mu.Unlock()
		}
		return f
	}
	code := m.Run()
	mu.Lock()
	defer mu.Unlock()
	for _, d := range diffs {
		fmt.Fprintln(os.Stderr, d)
		code = 1
	}
	os.Exit(code)
}

func TestAnAnswerNeedsAnAction(t *testing.T) {
	app := askGatedApp(t)
	srv := httptest.NewServer(Handler(app))
	t.Cleanup(srv.Close)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	for _, a := range []webv1.AskAction{webv1.AskAction_ASK_ACTION_UNSPECIFIED, 99} {
		_, err := c.RespondToAsk(context.Background(), connect.NewRequest(&webv1.RespondToAskRequest{AskId: 1, Action: a, Content: confirmed}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("action %v = %v, want InvalidArgument", a, err)
		}
	}
}

func TestDispatchReturnsATypedResult(t *testing.T) {
	srv := httptest.NewServer(Handler(askGatedApp(t)))
	t.Cleanup(srv.Close)
	c := webv1connect.NewHostServiceClient(srv.Client(), srv.URL)
	res, err := c.Dispatch(context.Background(), connect.NewRequest(&webv1.DispatchRequest{Line: "/approve"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Msg.GetResult(); got.GetKind() != string(host.CmdApproval) || got.GetApproval().GetMode() != "ask" {
		t.Errorf("/approve = %v", got)
	}
}
