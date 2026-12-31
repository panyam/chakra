package hostclient_test

import (
	"context"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/mcpkit/core"
)

func last(e *events, k host.HostEventKind) host.HostEvent {
	list, _ := e.snapshot()
	for _, ev := range slices.Backward(list) {
		if ev.Kind == k {
			return ev
		}
	}
	return host.HostEvent{}
}

// A terminal and a phone are on one session. What one changes shows on the
// other, and a browser that comes later reads the same settings.
func TestAChangeReachesEveryClientOnTheSession(t *testing.T) {
	cfg := &host.Config{
		Approval: &host.ApprovalConfig{Mode: "ask"},
		Connections: &host.ConnectionsConfig{Active: "local", Connections: map[string]host.ConnectionConfig{
			"local": {Type: "lmstudio", Model: "qwen"}, "cloud": {Type: "openai", Model: "gpt-5"},
		}},
	}
	build := func(host.ConnectionConfig) (agent.Provider, error) { return chakratest.NewStubProvider(), nil }
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProviderBuilder(build))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(server.Handler(app))
	t.Cleanup(srv.Close)
	client := func(by string) *hostclient.Session {
		return hostclient.New(srv.URL, hostclient.Options{By: by, RetryDelay: fast}).Session("")
	}
	ctx := context.Background()
	terminal, phone := client("terminal"), client("phone")
	onTerminal, onPhone := follow(t, terminal, hostclient.EventOptions{}), follow(t, phone, hostclient.EventOptions{})

	if _, err := phone.DispatchWith(ctx, "/provider cloud", hostclient.DispatchOptions{MessageID: "c1"}); err != nil {
		t.Fatal(err)
	}
	for name, seenBy := range map[string]*events{"terminal": onTerminal, "phone": onPhone} {
		seenBy.wait(t, "update on the "+name, seen(host.HostSessionUpdated))
		ev := last(seenBy, host.HostSessionUpdated)
		if ev.By != "phone" || ev.ClientMessageID != "c1" || ev.Message != "model: cloud (gpt-5)" || ev.Settings.ModelLabel != "cloud (gpt-5)" {
			t.Errorf("the %s reads %+v", name, ev)
		}
	}
	if _, err := terminal.Dispatch(ctx, "/approve allow"); err != nil {
		t.Fatal(err)
	}
	onPhone.wait(t, "approval mode", func([]host.HostEvent) bool { return onPhone.count(host.HostSessionUpdated) == 2 })
	if ev := last(onPhone, host.HostSessionUpdated); ev.By != "terminal" || ev.Settings.ApprovalMode != "allow" {
		t.Errorf("the phone reads %+v", ev)
	}
	if _, err := terminal.Dispatch(ctx, "/tools"); err != nil {
		t.Fatal(err)
	}

	st, err := client("browser").Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.GetModelLabel() != "cloud (gpt-5)" || st.GetApprovalMode() != "allow" {
		t.Errorf("a client that came later reads model %q and approval mode %q", st.GetModelLabel(), st.GetApprovalMode())
	}
	if n := onPhone.count(host.HostSessionUpdated); n != 2 {
		t.Errorf("%d updates, want 2, since /tools changes nothing", n)
	}
}

func TestEveryClientReadsWhoSentAndWhoAnswered(t *testing.T) {
	f := newApp(t, true)
	srv := httptest.NewServer(server.Handler(f.app))
	t.Cleanup(srv.Close)
	client := func(by string) *hostclient.Session {
		return hostclient.New(srv.URL, hostclient.Options{By: by, RetryDelay: fast}).Session("")
	}
	ctx := context.Background()
	terminal, phone := client("terminal"), client("phone")
	onPhone := follow(t, phone, hostclient.EventOptions{})
	turn := submit(terminal, "go")
	onPhone.wait(t, "approval", seen(host.HostElicitRequest))
	if by := last(onPhone, host.HostUserInput).By; by != "terminal" {
		t.Errorf("the phone reads that %q sent the message", by)
	}
	ask := last(onPhone, host.HostElicitRequest)
	no := core.ElicitationResult{Action: "decline"}
	if err := phone.RespondToAsk(ctx, ask.AskID, no, ""); err != nil {
		t.Fatal(err)
	}
	f.release()
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
	onPhone.wait(t, "answer", seen(host.HostElicitResolved))
	if ev := last(onPhone, host.HostElicitResolved); ev.By != "phone" || ev.Action != "decline" || ev.Message != ask.Elicit.Message {
		t.Errorf("answered: %+v", ev)
	}
}

func TestALabelHasALimit(t *testing.T) {
	f := newApp(t, false)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{By: strings.Repeat("x", 65), RetryDelay: fast})
	defer stop()
	s, ctx := c.Session(""), context.Background()
	_, submitErr := s.Submit(ctx, "go", hostclient.SubmitOptions{})
	_, dispatchErr := s.DispatchWith(ctx, "/approve", hostclient.DispatchOptions{})
	for name, err := range map[string]error{
		"Submit": submitErr, "Dispatch": dispatchErr,
		"RespondToAsk": s.RespondToAsk(ctx, 1, core.ElicitationResult{Action: "accept"}, ""),
	} {
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s = %v, want InvalidArgument", name, err)
		}
	}
	if f.local.count(host.HostUserInput) != 0 {
		t.Error("the message ran")
	}
}
