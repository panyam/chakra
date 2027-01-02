package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// desk is a server whose chat and design sessions can message each other.
// Each kind of session has its own script for the model.
type desk struct {
	mgr  *SessionManager
	st   agent.RunStore
	stub map[string]*chakratest.StubProvider
	// ask makes each tool call wait for the user.
	ask bool
}

func (d *desk) app(id string, turns []chakratest.StubTurn) (*host.App, error) {
	d.stub[id] = chakratest.NewStubProvider(turns...)
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}
	if d.ask {
		cfg.Approval = &host.ApprovalConfig{Mode: "ask"}
	}
	return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(d.stub[id]), host.WithRunStore(d.st), host.WithExtension(d.mgr.Messaging(id)),
		// Nobody answers here. Each ask waits for its turn to end.
		host.WithElicitationUI(func(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
			<-ctx.Done()
			return core.ElicitationResult{}, ctx.Err()
		}))
}

func newDesk(t *testing.T, chat, design []chakratest.StubTurn, opts ...Option) *desk {
	t.Helper()
	d := &desk{st: store.NewInMemoryRunStore(), stub: map[string]*chakratest.StubProvider{}}
	d.mgr = NewSessionManagerFor(func(_ context.Context, s SessionSpec) (*host.App, error) { return d.app(s.ID, chat) }, d.st)
	opts = append(opts, WithProduct(Product{Name: "design", Build: func(_ context.Context, s SessionSpec) (*host.App, error) { return d.app(s.ID, design) }}))
	NewHostServiceWithSessions(d.mgr, opts...)
	t.Cleanup(d.mgr.CloseAll)
	return d
}

func toolCall(name string, args any) chakratest.StubTurn {
	raw, _ := core.MarshalRawJSON(args)
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: name, Args: raw}}}
}

func text(s string) chakratest.StubTurn { return chakratest.StubTurn{Text: s} }

func (d *desk) chat(t *testing.T, owner string) string {
	t.Helper()
	id, _, err := d.mgr.create(context.Background(), SessionInfo{Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (d *desk) design(t *testing.T) string {
	t.Helper()
	id, err := d.mgr.CreateProduct(context.Background(), "design")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// eventually waits for ok, which reads what a background turn did.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// read reports whether the session's model was given text in its nth call.
func (d *desk) read(id string, n int, text string) bool {
	reqs := d.stub[id].Requests()
	if len(reqs) < n {
		return false
	}
	for _, m := range reqs[n-1].Messages {
		if strings.Contains(m.Text, text) {
			return true
		}
	}
	return false
}

// The ticket's case, from the model's tool call to the other session's turn,
// once in one product and once across two.
func TestASessionTellsAnotherThatItsWorkIsDone(t *testing.T) {
	for _, across := range []bool{false, true} {
		var b string
		tell := toolCall("message_session", map[string]string{})
		d := newDesk(t, []chakratest.StubTurn{tell, text("told them")}, []chakratest.StubTurn{text("carrying on")})
		a := d.chat(t, "")
		if across {
			b = d.design(t)
		} else {
			b = d.chat(t, "")
		}
		args, _ := core.MarshalRawJSON(map[string]string{"session_id": b, "text": "the fix is in"})
		tell.ToolCalls[0].Args = args
		if _, err := d.mgr.Submit(context.Background(), SubmitRequest{SessionID: a, Input: "Fix the library"}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the other session's turn", func() bool { return d.read(b, 1, "the fix is in") })
		if !d.read(b, 1, `titled "Fix the library", a chat session`) {
			t.Errorf("across=%v: the receiver isn't told who wrote", across)
		}
		if !d.read(a, 2, "delivered") {
			t.Errorf("across=%v: the sender isn't told it was delivered", across)
		}
	}
}

func TestListSessionsShowsTheOthers(t *testing.T) {
	d := newDesk(t, []chakratest.StubTurn{toolCall("list_sessions", struct{}{}), text("ok")}, nil)
	a, b := d.chat(t, ""), d.design(t)
	if err := d.mgr.SetTitle(context.Background(), b, "Login screen"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mgr.Submit(context.Background(), SubmitRequest{SessionID: a, Input: "who is there?"}); err != nil {
		t.Fatal(err)
	}
	var got []listedSession
	msgs := d.stub[a].Requests()[1].Messages
	if err := json.Unmarshal([]byte(msgs[len(msgs)-1].Text), &got); err != nil {
		t.Fatalf("%v: %s", err, msgs[len(msgs)-1].Text)
	}
	if len(got) != 1 || got[0].SessionID != b || got[0].Title != "Login screen" || got[0].Product != "design" || got[0].Status != "idle" {
		t.Errorf("listed %+v", got)
	}
}

// slow holds a session's first model call open until release is closed.
type slow struct {
	agent.Provider
	started, release chan struct{}
}

func (s slow) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	select {
	case s.started <- struct{}{}:
		<-s.release
	default:
	}
	return s.Provider.Stream(ctx, req)
}

func TestTellMeWhenDoneSendsOneMessage(t *testing.T) {
	ctx := context.Background()
	d := newDesk(t, []chakratest.StubTurn{text("thanks")}, nil)
	a := d.chat(t, "")
	p := slow{Provider: chakratest.NewStubProvider(text("all 40 clips are rendered")), started: make(chan struct{}, 1), release: make(chan struct{})}
	app, err := host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""), host.WithProvider(p), host.WithRunStore(d.st))
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.mgr.Adopt(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	if pause, now, err := d.mgr.TellWhenDone(ctx, a, b); err != nil || !now || pause.Activity != host.ActivityIdle {
		t.Fatalf("an idle session: %+v, %v, %v", pause, now, err)
	}
	go app.RunTurn(ctx, "render the clips")
	<-p.started
	for range 2 { // the second changes nothing
		if _, now, err := d.mgr.TellWhenDone(ctx, a, b); err != nil || now {
			t.Fatalf("a running session: now=%v, %v", now, err)
		}
	}
	close(p.release)
	eventually(t, "the message", func() bool { return d.read(a, 1, "all 40 clips are rendered") })
	time.Sleep(100 * time.Millisecond)
	if n := len(d.stub[a].Requests()); n != 1 {
		t.Errorf("the waiting session ran %d model calls, want 1", n)
	}
}

func TestTellMeWhenDoneSaysASessionNeedsAnAnswer(t *testing.T) {
	ctx := context.Background()
	d := newDesk(t, []chakratest.StubTurn{text("thanks")}, []chakratest.StubTurn{toolCall("message_session", map[string]string{"session_id": "x", "text": "y"}), text("ok")})
	a := d.chat(t, "")
	d.ask = true
	b := d.design(t)
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	go d.mgr.Submit(turn, SubmitRequest{SessionID: b, Input: "go"})
	eventually(t, "the question", func() bool { i, _ := d.mgr.Info(ctx, b); return i.Activity == host.ActivityWaiting })
	pause, now, err := d.mgr.TellWhenDone(ctx, a, b)
	if err != nil || !now || pause.Activity != host.ActivityWaiting || !strings.Contains(pause.Text, "message_session") {
		t.Errorf("got %+v, now=%v, %v; want the question", pause, now, err)
	}
	if m := pauseMessage(SessionInfo{ID: b}, pause); m.Event != EventSessionNeedsAnswer {
		t.Errorf("event = %q", m.Event)
	}
}

func TestWhoMayMessageWhom(t *testing.T) {
	ctx := context.Background()
	hello := host.SessionMessage{Text: "hi"}
	d := newDesk(t, []chakratest.StubTurn{text("ok")}, nil, WithIdentity(headerIdentity))
	ana, ana2, ben, nobody := d.chat(t, "ana"), d.chat(t, "ana"), d.chat(t, "ben"), d.chat(t, "")
	for _, c := range []struct {
		from, to string
		want     error
	}{
		{ana, ana2, nil},
		{ana, ben, ErrSessionNotFound},
		{ana, nobody, ErrSessionNotFound},
		{nobody, ana, ErrSessionNotFound},
		{ana, "no-such", ErrSessionNotFound},
		{ana, ana, ErrMessageSelf},
	} {
		if _, err := d.mgr.SendMessage(ctx, c.from, c.to, hello); !errors.Is(err, c.want) {
			t.Errorf("%s to %s: %v, want %v", c.from, c.to, err, c.want)
		}
		if _, _, err := d.mgr.TellWhenDone(ctx, c.from, c.to); !errors.Is(err, c.want) {
			t.Errorf("%s waiting for %s: %v, want %v", c.from, c.to, err, c.want)
		}
	}
	if got := d.mgr.Peers(ctx, ana); len(got) != 1 || got[0].ID != ana2 {
		t.Errorf("Ana's session sees %+v", got)
	}
	if got := d.mgr.Peers(ctx, nobody); got != nil {
		t.Errorf("a session without an owner sees %+v", got)
	}
}

func TestMessagesFromOneSessionToAnotherAreLimitedByTheHour(t *testing.T) {
	ctx := context.Background()
	d := newDesk(t, nil, nil)
	now := time.Now()
	d.mgr.messaging.now = func() time.Time { return now }
	a, b, c := d.chat(t, ""), d.chat(t, ""), d.chat(t, "")
	for i := range MaxMessagesPerHour {
		if _, err := d.mgr.SendMessage(ctx, a, b, host.SessionMessage{Text: "hi"}); err != nil {
			t.Fatalf("message %d: %v", i+1, err)
		}
	}
	if _, err := d.mgr.SendMessage(ctx, a, b, host.SessionMessage{Text: "hi"}); !errors.Is(err, ErrMessageRate) {
		t.Errorf("one more: %v, want ErrMessageRate", err)
	}
	if _, err := d.mgr.SendMessage(ctx, a, c, host.SessionMessage{Text: "hi"}); err != nil {
		t.Errorf("to another session: %v", err)
	}
	now = now.Add(time.Hour)
	if _, err := d.mgr.SendMessage(ctx, a, b, host.SessionMessage{Text: "hi"}); err != nil {
		t.Errorf("an hour later: %v", err)
	}
}

// The server restarted, and nobody has opened the receiver since.
func TestAMessageLoadsASessionThatIsNotLoaded(t *testing.T) {
	ctx := context.Background()
	d := newDesk(t, []chakratest.StubTurn{text("on it")}, nil)
	a, b := d.chat(t, ""), d.chat(t, "")
	d.mgr.CloseAll()
	delete(d.stub, b)
	if _, err := d.mgr.SendMessage(ctx, a, b, host.SessionMessage{Text: "it's in"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the reloaded session's turn", func() bool { return d.read(b, 1, "it's in") })
}

func TestAProgramMessagesASession(t *testing.T) {
	ctx := context.Background()
	d := newDesk(t, []chakratest.StubTurn{text("on it")}, nil)
	srv := identityServer(t, d.mgr)
	mine := d.chat(t, "ana")
	send := func(user string, req *webv1.MessageSessionRequest) (string, connect.Code) {
		resp, err := userClient(srv, user).MessageSession(ctx, connect.NewRequest(req))
		if err != nil {
			return "", connect.CodeOf(err)
		}
		return resp.Msg.GetMessageId(), 0
	}
	if id, code := send("ana", &webv1.MessageSessionRequest{SessionId: mine, FromName: "nightly build", Text: "it's green", DataJson: `{"run":7}`}); code != 0 || id == "" {
		t.Fatalf("got id %q, code %v", id, code)
	}
	eventually(t, "the session's turn", func() bool { return d.read(mine, 1, "it's green") })
	if !d.read(mine, 1, `a program, titled "nightly build"`) {
		t.Error("the model isn't told who sent it")
	}
	for name, c := range map[string]struct {
		user string
		req  *webv1.MessageSessionRequest
		want connect.Code
	}{
		"another user's session": {"ben", &webv1.MessageSessionRequest{SessionId: mine, FromName: "x", Text: "hi"}, connect.CodePermissionDenied},
		"no sender":              {"ana", &webv1.MessageSessionRequest{SessionId: mine, Text: "hi"}, connect.CodeInvalidArgument},
		"nothing to say":         {"ana", &webv1.MessageSessionRequest{SessionId: mine, FromName: "x"}, connect.CodeInvalidArgument},
		"bad JSON":               {"ana", &webv1.MessageSessionRequest{SessionId: mine, FromName: "x", Event: "e", DataJson: "{"}, connect.CodeInvalidArgument},
	} {
		if _, code := send(c.user, c.req); code != c.want {
			t.Errorf("%s: %v, want %v", name, code, c.want)
		}
	}
	for range MaxMessagesPerHour {
		send("ana", &webv1.MessageSessionRequest{SessionId: mine, FromName: "chatty", Text: "hi"})
	}
	if _, code := send("ana", &webv1.MessageSessionRequest{SessionId: mine, FromName: "chatty", Text: "hi"}); code != connect.CodeResourceExhausted {
		t.Errorf("one message too many: %v", code)
	}
}
