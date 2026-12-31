package hostclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/hostclient"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
	mcpserver "github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

func fast(int) time.Duration { return 5 * time.Millisecond }

// events collects a session's events as JSON, so an in-process observer's
// list and a client's compare field by field.
type events struct {
	mu   sync.Mutex
	list []host.HostEvent
	json []string
}

func (e *events) On(ev host.HostEvent) {
	b, _ := json.Marshal(ev)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
	e.json = append(e.json, string(b))
}

func (e *events) clear() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list, e.json = nil, nil
}

func (e *events) snapshot() ([]host.HostEvent, []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.list), slices.Clone(e.json)
}

func (e *events) count(k host.HostEventKind) int {
	list, _ := e.snapshot()
	n := 0
	for _, ev := range list {
		if ev.Kind == k {
			n++
		}
	}
	return n
}

func (e *events) wait(t *testing.T, what string, ok func([]host.HostEvent) bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if list, _ := e.snapshot(); ok(list) {
			return
		}
	}
	_, js := e.snapshot()
	t.Fatalf("no %s; events:\n%s", what, strings.Join(js, "\n"))
}

func seen(k host.HostEventKind) func([]host.HostEvent) bool {
	return func(l []host.HostEvent) bool {
		return slices.ContainsFunc(l, func(ev host.HostEvent) bool { return ev.Kind == k })
	}
}

// heldTool is an MCP server with one tool, hold, that runs until release.
func heldTool(t *testing.T) (url string, release func()) {
	t.Helper()
	ch := make(chan struct{})
	release = sync.OnceFunc(func() { close(ch) })
	srv := testutil.NewTestServer()
	srv.Register(core.TextTool[struct{}]("hold", "Runs until released", func(ctx core.ToolContext, _ struct{}) (string, error) {
		select {
		case <-ch:
			return "held", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}))
	ts := httptest.NewServer(srv.Handler(mcpserver.WithStreamableHTTP(true)))
	t.Cleanup(func() { release(); ts.Close() })
	return ts.URL + "/mcp", release
}

// leaveToClients never answers, so an approval waits for a client.
func leaveToClients(ctx context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	<-ctx.Done()
	return core.ElicitationResult{}, ctx.Err()
}

type fixture struct {
	app     *host.App
	local   *events
	stub    *chakratest.StubProvider
	release func()
}

// newApp builds a stored session whose first turn calls hold and then
// answers. With approvals on, the call asks first.
func newApp(t *testing.T, approve bool) *fixture {
	t.Helper()
	url, release := heldTool(t)
	cfg := &host.Config{
		Servers: []host.ServerConfig{{ID: "srv", URL: url}},
		Model:   host.ModelConfig{BaseURL: "http://stub", Model: "stub-model"},
	}
	if approve {
		cfg.Approval = &host.ApprovalConfig{Mode: "ask"}
	}
	f := &fixture{local: &events{}, release: release, stub: chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "hold", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		chakratest.StubTurn{Text: "answer"},
		chakratest.StubTurn{Text: "second answer"},
	)}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProvider(f.stub), host.WithObserver(f.local), host.WithElicitationUI(leaveToClients), host.WithRunStore(store.NewInMemoryRunStore()))
	if err != nil {
		t.Fatal(err)
	}
	f.app = app
	t.Cleanup(func() { app.Close() })
	return f
}

// follow streams s into the returned list until the test ends.
func follow(t *testing.T, s *hostclient.Session, o hostclient.EventOptions) *events {
	t.Helper()
	got := &events{}
	o.Event = got.On
	reset := o.Reset
	o.Reset = func() {
		got.clear()
		if reset != nil {
			reset()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Events(ctx, o) }()
	t.Cleanup(func() { cancel(); <-done })
	return got
}

func submit(s *hostclient.Session, text string) <-chan error {
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := s.Submit(ctx, text, hostclient.SubmitOptions{})
		done <- err
	}()
	return done
}

// The in-process side is App.Subscribe, which numbers the asks. A plain
// observer gets the same events without the ids.
func TestAClientSeesWhatAnInProcessSubscriberSees(t *testing.T) {
	f := newApp(t, true)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	s, ctx := c.Session(""), context.Background()
	local := &events{}
	subCtx, unsubscribe := context.WithCancel(ctx)
	defer unsubscribe()
	sub := f.app.Subscribe(subCtx)
	go func() {
		for ev := range sub {
			local.On(ev)
		}
	}()
	remote := follow(t, s, hostclient.EventOptions{})

	turn := submit(s, "go")
	remote.wait(t, "approval", seen(host.HostElicitRequest))
	list, _ := remote.snapshot()
	ask := list[slices.IndexFunc(list, func(ev host.HostEvent) bool { return ev.Kind == host.HostElicitRequest })]
	yes := core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": true}}
	if err := s.RespondToAsk(ctx, ask.AskID, yes, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.RespondToAsk(ctx, ask.AskID, yes, "test"); !errors.Is(err, hostclient.ErrAskClosed) {
		t.Errorf("a second answer returned %v, want ErrAskClosed", err)
	}
	f.release()
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
	if res, err := s.Dispatch(ctx, "/tools"); err != nil || res.Kind != host.CmdTools || len(res.Tools) == 0 {
		t.Errorf("/tools = %+v, %v", res, err)
	}
	if _, err := s.Dispatch(ctx, "/nope"); !errors.Is(err, host.ErrUnknownCommand) {
		t.Errorf("/nope = %v, want ErrUnknownCommand", err)
	}

	seenAll, _ := f.local.snapshot()
	local.wait(t, "last event", func(l []host.HostEvent) bool { return len(l) >= len(seenAll) })
	_, want := local.snapshot()
	remote.wait(t, "last event", func(l []host.HostEvent) bool { return len(l) >= len(want) })
	_, got := remote.snapshot()
	for i := range max(len(want), len(got)) {
		var w, g string
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if w != g {
			t.Errorf("event %d differs\n in process: %s\n     client: %s", i, w, g)
		}
	}
	for _, k := range []host.HostEventKind{host.HostUserInput, host.HostRunnerEvent, host.HostElicitRequest, host.HostElicitResolved, host.HostTurnDone, host.HostSessionChanged} {
		if remote.count(k) == 0 {
			t.Errorf("the session had no %s, so this test didn't compare one", k)
		}
	}
}

// Both the event stream and the waiting Submit lose their connection while a
// tool runs. The stream continues, and the message isn't run a second time.
func TestADropMidTurnRepeatsAndLosesNothing(t *testing.T) {
	f := newApp(t, false)
	srv := httptest.NewServer(server.Handler(f.app))
	t.Cleanup(srv.Close)
	s := hostclient.New(srv.URL, hostclient.Options{RetryDelay: fast}).Session("")
	var mu sync.Mutex
	opens := 0
	remote := follow(t, s, hostclient.EventOptions{
		Reset: func() { t.Error("the client started over") },
		Connection: func(c hostclient.ConnectionState) {
			mu.Lock()
			defer mu.Unlock()
			if c.Open {
				opens++
			} else if c.Err == nil {
				t.Error("a drop with no Err")
			}
		},
	})
	opened := func() int { mu.Lock(); defer mu.Unlock(); return opens }

	turn := submit(s, "go")
	toolBegan := func(l []host.HostEvent) bool {
		return slices.ContainsFunc(l, func(ev host.HostEvent) bool { return ev.RunnerEvent.Kind == agent.EventToolBegin })
	}
	remote.wait(t, "tool-begin", toolBegan)
	for i := 1; i <= 3; i++ {
		srv.CloseClientConnections()
		for end := time.Now().Add(5 * time.Second); opened() <= i && time.Now().Before(end); {
			time.Sleep(2 * time.Millisecond)
		}
		if opened() <= i {
			t.Fatalf("not connected again after drop %d", i)
		}
	}
	f.release()
	if err := <-turn; err != nil {
		t.Fatalf("Submit across the drops: %v", err)
	}
	remote.wait(t, "turn-done", seen(host.HostTurnDone))
	_, want := f.local.snapshot()
	_, got := remote.snapshot()
	if !slices.Equal(got, want) {
		t.Errorf("events across the drops:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := len(f.stub.Requests()); n != 2 {
		t.Errorf("%d model calls, want 2: the turn's own two", n)
	}
}

func TestAnUnusableCursorStartsOver(t *testing.T) {
	f := newApp(t, false)
	f.release()
	if err := f.app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	resets := make(chan struct{}, 8)
	remote := follow(t, c.Session(""), hostclient.EventOptions{After: "6.abc.1:another-run", Reset: func() { resets <- struct{}{} }})
	remote.wait(t, "turn-done", seen(host.HostTurnDone))
	if len(resets) != 1 {
		t.Errorf("%d resets, want 1", len(resets))
	}
	if n := remote.count(host.HostUserInput); n != 1 {
		t.Errorf("%d user-input events, want 1", n)
	}
}

func TestEventsAfterACursorSkipsTheEarlierOnes(t *testing.T) {
	f := newApp(t, false)
	f.release()
	if err := f.app.RunTurn(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	past, _ := f.local.snapshot()
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	remote := follow(t, c.Session(""), hostclient.EventOptions{After: past[len(past)-1].Cursor})
	if err := <-submit(c.Session(""), "two"); err != nil {
		t.Fatal(err)
	}
	remote.wait(t, "turn-done", seen(host.HostTurnDone))
	list, _ := remote.snapshot()
	if list[0].Kind != host.HostUserInput || list[0].Message != "two" {
		t.Errorf("first event = %s %q, want the second turn's input", list[0].Kind, list[0].Message)
	}
}

func TestEventsReturnsWhenRetryingCantHelp(t *testing.T) {
	f := newApp(t, false)
	srv := httptest.NewServer(server.Guard(server.Handler(f.app), server.GuardOptions{Token: "secret"}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name, token, session string
		want                 connect.Code
	}{
		{"wrong token", "guess", "", connect.CodeUnauthenticated},
		{"no such session", "secret", "gone", connect.CodeNotFound},
	} {
		s := hostclient.New(srv.URL, hostclient.Options{Token: tc.token, RetryDelay: fast}).Session(tc.session)
		if err := s.Events(ctx, hostclient.EventOptions{}); connect.CodeOf(err) != tc.want {
			t.Errorf("%s: Events = %v, want %v", tc.name, err, tc.want)
		}
		if _, err := s.Submit(ctx, "hi", hostclient.SubmitOptions{}); connect.CodeOf(err) != tc.want {
			t.Errorf("%s: Submit = %v, want %v", tc.name, err, tc.want)
		}
	}
	st, err := hostclient.New(srv.URL, hostclient.Options{Token: "secret"}).Session("").Status(ctx)
	if err != nil || !strings.Contains(st.GetModelLabel(), "stub-model") || !slices.Contains(st.GetFeatures(), "interrupt-tool-calls") || slices.Contains(st.GetFeatures(), "teleport") {
		t.Errorf("status with the token = %+v, %v", st, err)
	}
}

func TestStoppingWork(t *testing.T) {
	f := newApp(t, false)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	s, ctx := c.Session(""), context.Background()
	remote := follow(t, s, hostclient.EventOptions{})
	turn := submit(s, "go")
	remote.wait(t, "tool-begin", func(l []host.HostEvent) bool {
		return slices.ContainsFunc(l, func(ev host.HostEvent) bool { return ev.RunnerEvent.Kind == agent.EventToolBegin })
	})
	if ok, err := s.Cancel(ctx, "another-turn"); ok || err != nil {
		t.Errorf("Cancel of another turn = %v, %v", ok, err)
	}
	if ok, err := s.Cancel(ctx, ""); !ok || err != nil {
		t.Errorf("Cancel = %v, %v", ok, err)
	}
	if err := <-turn; !errors.Is(err, host.ErrTurnCancelled) {
		t.Errorf("Submit of a cancelled turn = %v, want ErrTurnCancelled", err)
	}
	if ids, err := s.InterruptCalls(ctx, ""); len(ids) != 0 || err != nil {
		t.Errorf("InterruptCalls with nothing running = %v, %v", ids, err)
	}
}

func TestInterruptCallsLetsTheTurnGoOn(t *testing.T) {
	f := newApp(t, false)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	s := c.Session("")
	remote := follow(t, s, hostclient.EventOptions{})
	turn := submit(s, "go")
	remote.wait(t, "tool-begin", func(l []host.HostEvent) bool {
		return slices.ContainsFunc(l, func(ev host.HostEvent) bool { return ev.RunnerEvent.Kind == agent.EventToolBegin })
	})
	if ids, err := s.InterruptCalls(context.Background(), "", "c1"); err != nil || !slices.Equal(ids, []string{"c1"}) {
		t.Errorf("InterruptCalls = %v, %v", ids, err)
	}
	if err := <-turn; err != nil {
		t.Errorf("the turn ended with %v", err)
	}
}

func TestSessionsAndCommands(t *testing.T) {
	mgr := server.NewSessionManager(func(context.Context) (*host.App, error) {
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}}, io.Discard, strings.NewReader(""), host.WithProvider(chakratest.NewStubProvider()))
	})
	t.Cleanup(mgr.CloseAll)
	c, stop := hostclient.InProcess(server.HandlerWithSessions(mgr), hostclient.Options{})
	defer stop()
	ctx := context.Background()
	s, err := c.CreateSession(ctx, hostclient.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.Sessions(ctx)
	if err != nil || len(list) != 1 || list[0].GetSessionId() != s.ID() || list[0].GetCreatedAt().AsTime().Unix() <= 0 {
		t.Errorf("Sessions = %+v, %v; want the new one", list, err)
	}
	cmds, err := s.Commands(ctx)
	if i := slices.IndexFunc(cmds, func(c *webv1.CommandInfo) bool { return c.GetName() == "sessions" }); err != nil || i < 0 || !cmds[i].Completes || cmds[i].Help == "" {
		t.Errorf("Commands = %+v, %v", cmds, err)
	}
	if got, err := s.CompleteCommand(ctx, "/sessions", "mo"); err != nil || !slices.Equal(got, []string{"more"}) {
		t.Errorf("CompleteCommand = %v, %v", got, err)
	}
	if _, err := s.CompleteCommand(ctx, "nope", ""); !errors.Is(err, host.ErrUnknownCommand) {
		t.Errorf("CompleteCommand of an unknown command = %v", err)
	}
}

func TestInProcessStopEndsTheStream(t *testing.T) {
	f := newApp(t, false)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	opened := make(chan bool, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.Session("").Events(ctx, hostclient.EventOptions{Connection: func(s hostclient.ConnectionState) {
			select {
			case opened <- s.Open:
			default:
			}
		}})
	}()
	if !<-opened {
		t.Fatal("the stream didn't open")
	}
	stop()
	if <-opened {
		t.Error("the stream is open after stop")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Events = %v, want context.Canceled", err)
	}
}

// A connection that breaks partway through a frame gives connect's
// InvalidArgument, the code a server also sends for a bad request. The client
// has to tell them apart and connect again.
func TestAFrameCutInHalfIsADrop(t *testing.T) {
	f := newApp(t, false)
	f.release()
	var calls atomic.Int32
	real := server.Handler(f.app)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/Watch") || calls.Add(1) > 1 {
			real.ServeHTTP(w, r)
			return
		}
		// Flags and two of the four length bytes of the first frame.
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		_, _ = w.Write([]byte{0, 0, 0})
	}))
	t.Cleanup(srv.Close)
	s := hostclient.New(srv.URL, hostclient.Options{RetryDelay: fast}).Session("")
	remote := follow(t, s, hostclient.EventOptions{})
	if err := <-submit(s, "go"); err != nil {
		t.Fatal(err)
	}
	remote.wait(t, "turn-done", seen(host.HostTurnDone))
}

// A client that didn't watch asks what the agent did, while a tool runs and
// after, and then follows from the last page.
func TestListingASessionThenFollowingIt(t *testing.T) {
	f := newApp(t, false)
	c, stop := hostclient.InProcess(server.Handler(f.app), hostclient.Options{RetryDelay: fast})
	defer stop()
	s, ctx := c.Session(""), context.Background()
	turn := submit(s, "go")
	f.local.wait(t, "tool-begin", func(l []host.HostEvent) bool {
		return slices.ContainsFunc(l, func(ev host.HostEvent) bool { return ev.RunnerEvent.Kind == agent.EventToolBegin })
	})
	if calls, err := s.ToolCalls(ctx); err != nil || len(calls) != 1 || calls[0].Name != "hold" || calls[0].Status != hostclient.ToolRunning {
		t.Errorf("while the tool runs, ToolCalls = %+v, %v", calls, err)
	}
	f.release()
	if err := <-turn; err != nil {
		t.Fatal(err)
	}
	if calls, err := s.ToolCalls(ctx); err != nil || len(calls) != 1 || calls[0].Status != hostclient.ToolDone || calls[0].Result == nil {
		t.Errorf("after the turn, ToolCalls = %+v, %v", calls, err)
	}

	_, want := f.local.snapshot()
	var got []string
	o := hostclient.ListOptions{Limit: 3}
	for {
		page, err := s.ListEvents(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Events) > 3 {
			t.Errorf("a page of %d events, want at most 3", len(page.Events))
		}
		for _, ev := range page.Events {
			b, _ := json.Marshal(ev)
			got = append(got, string(b))
		}
		o.After = page.Next
		if !page.More {
			break
		}
	}
	remote := follow(t, s, hostclient.EventOptions{After: o.After})
	if err := <-submit(s, "again"); err != nil {
		t.Fatal(err)
	}
	remote.wait(t, "turn-done", seen(host.HostTurnDone))
	list, _ := remote.snapshot()
	if list[0].Kind != host.HostUserInput || list[0].Message != "again" {
		t.Errorf("following began with %s %q, want the new turn's input", list[0].Kind, list[0].Message)
	}
	if len(got) == 0 || got[len(got)-1] != want[len(want)-1] {
		t.Errorf("the last page doesn't end with the session's last event:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := s.ListEvents(ctx, hostclient.ListOptions{After: "1:another-run"}); !errors.Is(err, host.ErrCursorExpired) {
		t.Errorf("another run's cursor = %v, want ErrCursorExpired", err)
	}
}

// Alice and Bob have sessions on one server that share a run store and its blobs. Bob
// learns Alice's ref and asks his own session for it.
func TestAToolResultFromAnotherUsersSessionIsNotFound(t *testing.T) {
	runs := store.WithBlobs(store.NewInMemoryRunStore(), store.NewInMemoryBlobStore())
	names := make(chan string, 2)
	names <- "alice"
	names <- "bob"
	mgr := server.NewSessionManager(func(context.Context) (*host.App, error) {
		who := <-names
		tools := agent.NewFuncSource()
		if err := agent.AddFunc(tools, "dump", "Dumps", func(context.Context, struct{}) (string, error) {
			return strings.Repeat(who+" ", 2000), nil
		}); err != nil {
			return nil, err
		}
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "m"}, Offload: &host.OffloadConfig{}}, io.Discard, strings.NewReader(""),
			host.WithToolSource("site", tools), host.WithRunStore(runs),
			host.WithProvider(chakratest.NewStubProvider(
				chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "dump", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
				chakratest.StubTurn{Text: "done"})))
	})
	t.Cleanup(mgr.CloseAll)
	h := server.HandlerWithSessions(mgr, server.WithIdentity(func(r *http.Request) (string, error) {
		return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), nil
	}))
	ctx := context.Background()
	start := func(who string) (*hostclient.Session, string) {
		c, stop := hostclient.InProcess(h, hostclient.Options{Token: who})
		t.Cleanup(stop)
		s, err := c.CreateSession(ctx, hostclient.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := <-submit(s, "go"); err != nil {
			t.Fatal(err)
		}
		calls, err := s.ToolCalls(ctx)
		if err != nil || len(calls) != 1 {
			t.Fatalf("%s's calls = %+v, %v", who, calls, err)
		}
		ref, ok := agent.OffloadedRef(calls[0].Result)
		if !ok {
			t.Fatalf("%s's result wasn't offloaded: %+v", who, calls[0].Result)
		}
		return s, ref
	}
	alice, ref := start("alice")
	bob, _ := start("bob")
	if res, err := alice.ToolResult(ctx, ref); err != nil || !strings.HasPrefix(res.Content[0].Text, "alice alice") {
		t.Errorf("alice's own result = %v", err)
	}
	if _, err := bob.ToolResult(ctx, ref); !errors.Is(err, hostclient.ErrNoToolResult) {
		t.Errorf("bob asking his session for alice's ref = %v, want ErrNoToolResult", err)
	}
}
