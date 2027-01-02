// Package server is the network side of host.App. It exposes Apps over a
// Connect RPC service, HostService, with a live event stream, so any client
// can drive the same running agent: a browser, a terminal, a script. The
// service is a thin projection. It holds only a SessionManager of *App and
// translates each RPC to an App method. No proto type leaks back into the
// host package (CONSTRAINTS.md A4), and nothing here serves a page. A surface
// adds its own pages beside HostService.Handler, as surfaces/web does.
//
// One server can host many concurrent conversations. Each RPC carries a
// session_id routing field, and the SessionManager uses it to select the
// RPC's App. An empty session_id resolves to a default session created at
// startup. So a single-surface client written before multi-session support
// still works unchanged.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/server/internal/wire"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// HostService is the Connect handler that bridges HostService RPCs to the App
// selected by each request's session_id. Embedding UnimplementedHostServiceHandler
// keeps it forward-compatible when the proto gains methods.
type HostService struct {
	webv1connect.UnimplementedHostServiceHandler
	sessions *SessionManager
	// watchWindow, when set, ends each Watch after this long. See WithWatchWindow.
	watchWindow time.Duration
	// build, when set, makes each CreateSession's App from the request's
	// provider spec. See WithSessionBuilder.
	build SessionBuilder
	// private hides sessions from anyone without the id. See WithPrivateSessions.
	private bool
	// products are the other kinds of session this server builds. See
	// WithProduct.
	products []Product
	// presets are how a new session can behave. See WithPresets.
	presets Presets
	// chatSources are what every chat session works on. See WithChatSources.
	chatSources []Source
	links       Links
	// identity names the caller of each request. See WithIdentity.
	identity Identity
}

// Product is a kind of session a server builds besides its default, such as
// agentweb's coding agent (#178). Sessions of every product live in the same
// SessionManager, and ListSessions returns them all.
//
// A product isn't a profile. A profile, the --profile flag, is an account,
// with its keys, its config and its sessions. One server runs one profile and
// can have several products.
type Product struct {
	// Name is what CreateSessionRequest.product asks for, such as "coding".
	// "" and "chat" mean the default and can't be used.
	Name string

	// Title and Description are what ListProducts returns for a "new
	// session" picker, such as "Coding agent" and a line on what it can do.
	// Both are optional.
	Title       string
	Description string

	// Path is where this product's pages are served, such as "/code/". The
	// list of its sessions is at sessions under it, and each session is at
	// sessions/{id}. Empty serves no pages. It can't be ChatPath.
	Path string

	// Sources lists what a session can work on, for a "new session" picker,
	// and CreateSession takes their ids. It is called for each request, so
	// the list and a source's branch can change. Nil means there is nothing
	// to pick.
	Sources func(ctx context.Context) []Source

	// Build makes the App for the session, on spec.Sources. Its error goes
	// back to the caller as FailedPrecondition, so it should say what the
	// server is missing. With a session store, Build also rebuilds a session
	// after a restart, under the same id, so anything it keeps on disk should
	// be found by the id. Session ids are unpredictable and safe to use as a
	// directory name.
	Build func(ctx context.Context, spec SessionSpec) (*host.App, error)

	// Close removes what Build left on disk for session id. It runs once the
	// session can't come back: when CloseSession closes it or the server shuts
	// down, on a server with no session store, and when its creation fails.
	// With a store the files stay, because the session can be resumed. Nil
	// leaves everything in place.
	Close func(id string)
}

// ChatPath is where the default product's pages are served.
const ChatPath = "/chat/"

// WithProduct adds a kind of session CreateSession can build by name. Its
// sessions' ids start with the name and a dash, so the name can't hold a dash.
func WithProduct(p Product) Option {
	return func(s *HostService) { s.products = append(s.products, p) }
}

// Presets are the ways a server lets a new session's agent behave, such as
// "coding" or "reviewer". A Product says which pages show a session and what it
// works on. A preset says how its agent acts there, so a session of any product
// can have any preset (#811).
type Presets struct {
	// List returns the presets for a picker. It is called for each request, so
	// the list can change. Names with no description are fine.
	List func() []Preset
	// Check returns why the server can't use preset, and nil when it can. It
	// runs before the session is built, and its error goes to the client.
	// A client wrote preset, so Check must not read it as a file path.
	Check func(preset string) error
}

// Preset is one entry of Presets.List.
type Preset struct{ Name, Description string }

// WithPresets lets CreateSession pick a preset. The factory and each
// Product.Build get it as SessionSpec.Preset and act on it. Without this
// option, a request with a preset is refused. A server with a session builder
// (WithSessionBuilder) has none, since the builder doesn't see it.
func WithPresets(p Presets) Option {
	return func(s *HostService) { s.presets = p }
}

// WithChatSources says what every chat session works on, such as the folders the
// server's default App has. ListSessions returns them for each chat session, so
// a client can group its list by folder. They change nothing a session can
// reach, and a client can't pick among them. A folder's ID is its absolute path.
func WithChatSources(sources ...Source) Option {
	return func(s *HostService) { s.chatSources = sources }
}

// SessionBuilder makes a session's App from the provider in a CreateSession
// request. spec may be nil when the request named none, and the builder
// decides whether that's allowed. The caller gets its error as
// InvalidArgument, so the error should say what to fix and never echo the key.
type SessionBuilder func(ctx context.Context, spec *webv1.ProviderSpec) (*host.App, error)

// WithSessionBuilder makes CreateSession build each App with b from the
// request's provider spec, instead of with the SessionManager's factory. With
// it a browser brings its own key, and the server needs none of its own.
func WithSessionBuilder(b SessionBuilder) Option {
	return func(s *HostService) { s.build = b }
}

// WithPrivateSessions makes a session reachable only by its id. An empty
// session_id no longer routes to a default session, and ListSessions is
// refused. Imagine a stranger reaches the server. They can't find another
// person's session, so they can't drive it or use its key. Session ids are 128
// random bits, so holding one is the credential.
func WithPrivateSessions() Option {
	return func(s *HostService) { s.private = true }
}

// Identity names the signed-in user who sent r, as a subject such as a
// token's sub claim. An error, or an empty subject, refuses the request with
// Unauthenticated, and the error's text goes back to the caller.
// rooms.JoinOptions.Subject has the same shape, so one function can name the
// user to both the agent's session and the page's room.
type Identity func(r *http.Request) (string, error)

// WithIdentity gives each session an owner. CreateSession records the
// caller's subject. Every call on a session from another subject is
// refused with PermissionDenied, and ListSessions returns only the
// caller's sessions. A session with no owner, such as the default one or
// one stored before the server had identities, is reachable by nobody.
//
// With a session store, each session's App sees only its owner's runs
// (host.App.ScopeRuns). So a user's /sessions lists their own past runs, and
// /resume can't load another user's. The manager applies the scope itself,
// and factories need no change.
//
// id runs on every API request, so it should be cheap: verify a token or
// read a session cookie. It only runs when the service is mounted through
// Handler or HandlerWithSessions. Mounted any other way, every session call
// is refused, rather than run with no owner check.
func WithIdentity(id Identity) Option {
	return func(s *HostService) { s.identity = id }
}

// IdentityFromValidator adapts an mcpkit core.AuthValidator to an Identity,
// so a host that already guards its MCP endpoint with ext/auth or oneauth can
// name web users the same way. The validator must also be a
// core.ClaimsProvider. The subject is core.PrincipalFor(claims), which
// includes the tenant when there is one.
func IdentityFromValidator(v core.AuthValidator) Identity {
	return func(r *http.Request) (string, error) {
		if err := v.Validate(r); err != nil {
			return "", err
		}
		cp, ok := v.(core.ClaimsProvider)
		if !ok {
			return "", errors.New("web: the auth validator provides no claims, so it can't name the user")
		}
		return core.PrincipalFor(cp.Claims(r)), nil
	}
}

// identityKey is the context key HostService.Handler stores the caller's identity
// under.
type identityKey struct{}

// caller is what HostService.Handler resolved for one request.
type caller struct {
	subject string
	err     error
}

// withCaller resolves the request's subject with id and stores it in the
// request's context for the RPC handlers.
func withCaller(id Identity, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sub, err := id(r)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, caller{subject: sub, err: err})))
	})
}

// SubjectFrom returns the signed-in user behind ctx, as WithIdentity resolved
// it. A session factory or builder calls it to learn whose session it builds.
// It runs for CreateSession, and again when a store-backed manager reloads a
// session after a restart. The reload runs only after the owner check, so the
// subject there is the session's owner.
//
// ok is false on a server without WithIdentity, and when the identity
// function failed or returned no subject. A request then never reaches a
// factory, since CreateSession refuses it first.
func SubjectFrom(ctx context.Context) (subject string, ok bool) {
	c, found := ctx.Value(identityKey{}).(caller)
	if !found || c.err != nil || c.subject == "" {
		return "", false
	}
	return c.subject, true
}

// subject returns the caller's subject, or "" on a server without an
// identity function. An unresolved or empty subject is Unauthenticated.
func (s *HostService) subject(ctx context.Context) (string, error) {
	if s.identity == nil {
		return "", nil
	}
	c, ok := ctx.Value(identityKey{}).(caller)
	switch {
	case !ok:
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("no identity on this request: mount HostService with Handler or HandlerWithSessions"))
	case c.err != nil:
		return "", connect.NewError(connect.CodeUnauthenticated, c.err)
	case c.subject == "":
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("not signed in"))
	}
	return c.subject, nil
}

// authorize refuses a call on session id from anyone but its owner. It does
// nothing on a server without an identity function.
func (s *HostService) authorize(ctx context.Context, id string) error {
	if s.identity == nil {
		return nil
	}
	sub, err := s.subject(ctx)
	if err != nil {
		return err
	}
	info, ok := s.sessions.Info(ctx, id)
	if !ok {
		return connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", id))
	}
	if info.Owner != sub {
		return connect.NewError(connect.CodePermissionDenied, fmt.Errorf("session %q belongs to another user", id))
	}
	return nil
}

// Option configures a HostService.
type Option func(*HostService)

// WithWatchWindow ends each Watch stream after d, and the client reconnects
// with its resume_after count. Some hosts, such as App Engine standard, buffer
// whole responses. They never deliver a stream that is still open, so this
// turns Watch into a long poll there. Zero, the default, keeps the stream open.
func WithWatchWindow(d time.Duration) Option {
	return func(s *HostService) { s.watchWindow = d }
}

// NewHostService wraps a single App as the default session, with no factory.
// An empty session_id routes to app, so the single-surface flow works
// unchanged. CreateSession is unavailable without a factory. Use
// NewHostServiceWithSessions to host multiple concurrent conversations.
func NewHostService(app *host.App) *HostService {
	mgr := NewSessionManager(nil)
	mgr.SetDefault(app)
	return &HostService{sessions: mgr}
}

// NewHostServiceWithSessions bridges a SessionManager, so one server hosts many
// concurrent conversations. The manager's default session backs the empty
// session_id; CreateSession mints new ones from the manager's factory.
//
// It panics on a product whose name is empty, "chat" or holds a dash, since
// that is a mistake in the server's own setup.
func NewHostServiceWithSessions(mgr *SessionManager, opts ...Option) *HostService {
	s := &HostService{sessions: mgr}
	for _, o := range opts {
		o(s)
	}
	for _, p := range s.products {
		if err := mgr.addProduct(p); err != nil {
			panic(err)
		}
	}
	if s.identity != nil || s.private {
		mgr.scoped = true
	}
	return s
}

// appFor resolves a request's session_id to its App, or a Connect CodeNotFound
// error when no such session exists. An empty session_id resolves to the
// default session. A store-backed manager rehydrates a session that is not
// cached, for example after a restart. ctx covers the store round-trips it
// makes. An unknown run is still CodeNotFound.
func (s *HostService) appFor(ctx context.Context, sessionID string) (*host.App, error) {
	if (s.private || s.identity != nil) && sessionID == "" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no session_id: create a session first"))
	}
	if err := s.authorize(ctx, sessionID); err != nil {
		return nil, err
	}
	app, err := s.sessions.load(ctx, sessionID)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", sessionID))
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("this session can't open: %w", err))
	}
	return app, nil
}

// Watch streams the selected session's event log. It replays the session
// from the start (App.Subscribe), or from after the request's resume_cursor
// (App.SubscribeFrom), then sends live events until the client disconnects. Watch cancels the derived ctx on return. So the drain
// goroutine and its Subscription exit even when Send fails before the request
// ctx is observed.
func (s *HostService) Watch(ctx context.Context, req *connect.Request[webv1.WatchRequest], stream *connect.ServerStream[webv1.Frame]) error {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	if s.watchWindow > 0 {
		ctx, cancel = context.WithTimeout(ctx, s.watchWindow)
	}
	defer cancel()
	// Open the stream immediately with a ready sentinel (empty kind). The
	// Connect protocol flushes response headers on the first Send, so without
	// this a client attaching to an idle session would block on Watch until the
	// first real event. Clients skip a frame whose kind is empty.
	if err := stream.Send(&webv1.Frame{}); err != nil {
		return err
	}
	events, skip, err := watchEvents(ctx, app, req.Msg)
	if err != nil {
		return err
	}
	for ev := range events {
		if skip > 0 {
			skip--
			continue
		}
		if err := stream.Send(encodeEvent(ev)); err != nil {
			return err
		}
	}
	return nil
}

// watchEvents opens the event stream a Watch request asks for. A
// resume_cursor resumes after that cursor (App.SubscribeFrom). A cursor the
// session can't resume from is OUT_OF_RANGE, so the client starts over
// with an empty cursor. Without one, the stream replays from the start, and
// skip says how many events the deprecated resume_after count skips.
func watchEvents(ctx context.Context, app *host.App, req *webv1.WatchRequest) (<-chan host.HostEvent, uint64, error) {
	if c := req.GetResumeCursor(); c != "" {
		events, err := app.SubscribeFrom(ctx, c)
		if errors.Is(err, host.ErrCursorExpired) {
			return nil, 0, connect.NewError(connect.CodeOutOfRange, err)
		}
		return events, 0, err
	}
	//lint:ignore SA1019 resume_after stays for clients that predate resume_cursor.
	return app.Subscribe(ctx), req.GetResumeAfter(), nil
}

// Submit runs one conversational turn on the selected session. The turn's events
// stream on that session's Watch, and Submit returns when the turn finishes.
// A failed turn maps to a Connect error, and Watch also announces the failure
// as a HostTurnFailed frame. While a turn is running, the input is queued as a
// steer for it (App.Submit) and Submit returns at once with Steered set.
// The turn keeps running when the request ends early, and Submit returns
// Canceled at once. Only Cancel and closing the session stop the turn.
func (s *HostService) Submit(ctx context.Context, req *connect.Request[webv1.SubmitRequest]) (*connect.Response[webv1.SubmitResponse], error) {
	if _, err := s.appFor(ctx, req.Msg.GetSessionId()); err != nil {
		return nil, err
	}
	var opts host.TurnOptions
	if raw := req.Msg.GetResponseSchema(); raw != "" {
		if !json.Valid([]byte(raw)) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("response_schema is not JSON"))
		}
		opts.ResponseSchema = core.NewRawJSON(json.RawMessage(raw))
	}
	opts.ClientMessageID = req.Msg.GetClientMessageId()
	opts.By = req.Msg.GetBy()
	if err := checkLabel(opts.By); err != nil {
		return nil, err
	}
	// The turn runs past the request. A browser that drops the connection
	// mid-turn hasn't asked to stop, and Cancel is how it would. The handler
	// still returns when the request ends, so a server shutting down doesn't
	// wait on the turn before it closes the App.
	type result struct {
		steered bool
		err     error
	}
	done := make(chan result, 1)
	turnCtx := core.DetachForBackground(ctx)
	go func() {
		res, err := s.sessions.Submit(turnCtx, SubmitRequest{SessionID: req.Msg.GetSessionId(), Input: req.Msg.GetInput(), Options: opts})
		done <- result{res.Steered, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, submitError(r.err)
		}
		return connect.NewResponse(&webv1.SubmitResponse{Steered: r.steered}), nil
	case <-ctx.Done():
		return nil, connect.NewError(connect.CodeCanceled, fmt.Errorf("the request ended; the turn keeps running: %w", ctx.Err()))
	}
}

// submitError maps a Submit error to its Connect code. A cancelled turn is
// CodeCanceled, and a client_message_id sent with other input is
// CodeAlreadyExists.
func submitError(err error) error {
	switch {
	case errors.Is(err, host.ErrTurnCancelled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, host.ErrClientMessageIDReused):
		return connect.NewError(connect.CodeAlreadyExists, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}

// Cancel stops the selected session's running turn (App.CancelTurn). A
// turn_id that doesn't name the running turn, or no turn running, returns
// cancelled false and no error.
func (s *HostService) Cancel(ctx context.Context, req *connect.Request[webv1.CancelRequest]) (*connect.Response[webv1.CancelResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&webv1.CancelResponse{Cancelled: app.CancelTurn(req.Msg.GetTurnId())}), nil
}

// serverFeatures is GetStatusResponse.features.
var serverFeatures = []string{"client-message-id", "cancel", "interrupt-tool-calls", "list-commands", "complete-command", "list-events", "get-tool-result", "update-session", "get-session-links"}

const (
	maxListEvents      = 1000
	maxListEventsBytes = 1 << 20
)

// ListEvents returns one page of the selected session's events
// (App.ListEvents). A cursor the session can't continue from is OutOfRange,
// as in Watch.
func (s *HostService) ListEvents(ctx context.Context, req *connect.Request[webv1.ListEventsRequest]) (*connect.Response[webv1.ListEventsResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	page, err := app.ListEvents(ctx, host.ListEventsRequest{
		After:    req.Msg.GetAfter(),
		Kinds:    req.Msg.GetKinds(),
		Limit:    min(int(req.Msg.GetLimit()), maxListEvents),
		MaxBytes: maxListEventsBytes,
	})
	if errors.Is(err, host.ErrCursorExpired) {
		return nil, connect.NewError(connect.CodeOutOfRange, err)
	}
	if err != nil {
		return nil, err
	}
	resp := &webv1.ListEventsResponse{NextCursor: page.Next, More: page.More}
	for _, ev := range page.Events {
		resp.Frames = append(resp.Frames, encodeEvent(ev))
	}
	return connect.NewResponse(resp), nil
}

// GetToolResult returns an offloaded tool result that the selected session's
// events refer to (App.ToolResult). Any other ref is NotFound, so a caller
// can't tell whether another session has it.
func (s *HostService) GetToolResult(ctx context.Context, req *connect.Request[webv1.GetToolResultRequest]) (*connect.Response[webv1.GetToolResultResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	res, found, err := app.ToolResult(ctx, req.Msg.GetRef())
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("this session has no tool result %q", req.Msg.GetRef()))
	}
	return connect.NewResponse(&webv1.GetToolResultResponse{Result: wire.ToolResultToProto(res)}), nil
}

// InterruptToolCalls stops running tool calls of the selected session, and
// the turn goes on (App.InterruptCalls). It returns the calls it told to
// stop. No turn, another turn's turn_id, or no tool running returns none and
// no error.
func (s *HostService) InterruptToolCalls(ctx context.Context, req *connect.Request[webv1.InterruptToolCallsRequest]) (*connect.Response[webv1.InterruptToolCallsResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&webv1.InterruptToolCallsResponse{CallIds: app.InterruptCalls(req.Msg.GetTurnId(), req.Msg.GetCallIds()...)}), nil
}

// ListCommands returns the selected session's slash commands, in
// registration order. Extensions add commands, so sessions of different
// products can list different ones.
func (s *HostService) ListCommands(ctx context.Context, req *connect.Request[webv1.ListCommandsRequest]) (*connect.Response[webv1.ListCommandsResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	reg := app.Commands()
	resp := &webv1.ListCommandsResponse{}
	for _, name := range reg.Names() {
		c, ok := reg.Lookup(name)
		if !ok {
			continue
		}
		resp.Commands = append(resp.Commands, &webv1.CommandInfo{Name: c.Name, Aliases: c.Aliases, Help: c.Help, Completes: c.Complete != nil})
	}
	return connect.NewResponse(resp), nil
}

// CompleteCommand returns the arguments a command suggests for a prefix, and
// none for a command that suggests nothing. An unknown command is
// CodeInvalidArgument, as in Dispatch.
func (s *HostService) CompleteCommand(ctx context.Context, req *connect.Request[webv1.CompleteCommandRequest]) (*connect.Response[webv1.CompleteCommandResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	c, ok := app.Commands().Lookup(req.Msg.GetName())
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, host.ErrUnknownCommand)
	}
	resp := &webv1.CompleteCommandResponse{}
	if c.Complete != nil {
		resp.Values = c.Complete(req.Msg.GetPrefix())
	}
	return connect.NewResponse(resp), nil
}

// Dispatch runs a slash command on the selected session and returns its
// CmdResult. An unknown command is CodeInvalidArgument (a client can retry it as
// a turn); any other command error is CodeInternal. When the command changes the
// session, every Watch gets a session-updated event with the request's By.
func (s *HostService) Dispatch(ctx context.Context, req *connect.Request[webv1.DispatchRequest]) (*connect.Response[webv1.DispatchResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := checkLabel(req.Msg.GetBy()); err != nil {
		return nil, err
	}
	res, err := app.DispatchWith(ctx, req.Msg.GetLine(), host.DispatchOptions{By: req.Msg.GetBy(), ClientMessageID: req.Msg.GetClientMessageId()})
	if errors.Is(err, host.ErrUnknownCommand) {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&webv1.DispatchResponse{Result: wire.CommandToProto(res)}), nil
}

// maxLabel is the longest By a client may give itself, in bytes. The store
// keeps it with every message.
const maxLabel = 64

// checkLabel refuses a By that is too long to show beside a message.
func checkLabel(by string) error {
	if len(by) > maxLabel {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("by is %d bytes, and a client's label has at most %d", len(by), maxLabel))
	}
	return nil
}

// RespondToAsk answers a pending elicitation on the selected session. A client
// reads the AskID off a Frame and passes it here. First responder wins. An
// unknown or already-answered ask is CodeFailedPrecondition, because it is app
// state and not a transport failure. An answer with no action is
// CodeInvalidArgument. An empty By defaults to "web" so the
// resolved frame names the surface.
func (s *HostService) RespondToAsk(ctx context.Context, req *connect.Request[webv1.RespondToAskRequest]) (*connect.Response[webv1.RespondToAskResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	action := wire.AskActionFromProto(req.Msg.GetAction())
	if action == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("an answer needs an action: accept, decline or cancel"))
	}
	result := core.ElicitationResult{Action: action}
	if c := req.Msg.GetContent(); c != nil {
		result.Content = c.AsMap()
	}
	by := req.Msg.GetBy()
	if err := checkLabel(by); err != nil {
		return nil, err
	}
	if by == "" {
		by = "web"
	}
	// ask_id holds the event-log offset where the ask was announced (E2's
	// offset-based RespondToAsk). Cast it from int64 to int at the boundary.
	// Resolution goes through the log barrier. So a stale or already-answered
	// offset returns the log's ErrAlreadyResolved / ErrOffsetOutOfRange. That
	// error is app state, so it is reported as a failed precondition and not as
	// a transport failure.
	if err := app.RespondToAsk(int(req.Msg.GetAskId()), result, by); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&webv1.RespondToAskResponse{}), nil
}

// ListRuns returns one page of the runs in the selected session's RunStore.
// Without a RunStore it returns CodeFailedPrecondition, because that is app
// state. ListSessions lists the sessions themselves.
func (s *HostService) ListRuns(ctx context.Context, req *connect.Request[webv1.ListRunsRequest]) (*connect.Response[webv1.ListRunsResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	page, err := app.SessionsPage(ctx, req.Msg.GetCursor())
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	resp := &webv1.ListRunsResponse{NextCursor: page.NextCursor, ActiveRunId: app.RunID()}
	for _, r := range page.Runs {
		resp.Runs = append(resp.Runs, wire.RunToProto(r))
	}
	return connect.NewResponse(resp), nil
}

// GetStatus returns the selected session's active model label, run id and
// approval mode for the status line. It also returns the connections for the header's model
// picker.
func (s *HostService) GetStatus(ctx context.Context, req *connect.Request[webv1.GetStatusRequest]) (*connect.Response[webv1.GetStatusResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	names, active := app.Providers()
	return connect.NewResponse(&webv1.GetStatusResponse{
		ModelLabel:     app.ModelLabel(),
		RunId:          app.RunID(),
		Providers:      names,
		ActiveProvider: active,
		Features:       serverFeatures,
		ApprovalMode:   app.Settings().ApprovalMode,
	}), nil
}

// CreateSession builds a new App from the server's config as a fresh
// conversation, and returns its session_id. In the single-App case the server
// has no factory and returns CodeFailedPrecondition. A factory error is
// CodeInternal.
func (s *HostService) CreateSession(ctx context.Context, req *connect.Request[webv1.CreateSessionRequest]) (*connect.Response[webv1.CreateSessionResponse], error) {
	owner, err := s.subject(ctx)
	if err != nil {
		return nil, err
	}
	name := req.Msg.GetProduct()
	productd := name != "" && name != "chat"
	if req.Msg.GetProvider() != nil && (productd || s.build == nil) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("this server picks the model itself and takes no provider"))
	}
	preset := req.Msg.GetPreset().GetName()
	if req.Msg.GetPreset() != nil && preset == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("the preset has no name"))
	}
	if preset != "" {
		if s.presets.Check == nil || (s.build != nil && !productd) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("this server has no presets to pick"))
		}
		if err := s.presets.Check(preset); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
	}
	with := SessionInfo{Owner: owner, Preset: preset}
	if productd {
		return s.createProductSession(ctx, name, with, req.Msg.GetSourceIds())
	}
	if len(req.Msg.GetSourceIds()) > 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("a chat session has no sources to pick"))
	}
	if s.build != nil {
		app, err := s.build(ctx, req.Msg.GetProvider())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		id, err := s.sessions.adopt(ctx, app, owner)
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		return connect.NewResponse(&webv1.CreateSessionResponse{SessionId: id}), nil
	}
	id, _, err := s.sessions.create(ctx, with)
	if errors.Is(err, ErrNoSessionFactory) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&webv1.CreateSessionResponse{SessionId: id}), nil
}

// createProductSession builds a session of the named product and adds it to
// the roster. An unknown name is InvalidArgument, and it lists the names this
// server has.
func (s *HostService) createProductSession(ctx context.Context, name string, with SessionInfo, sources []string) (*connect.Response[webv1.CreateSessionResponse], error) {
	var have []string
	for _, p := range s.products {
		if p.Name != name {
			have = append(have, p.Name)
			continue
		}
		id, err := s.sessions.createProduct(ctx, name, with, sources)
		if errors.Is(err, ErrBadSource) {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("product %q: %w", name, err))
		}
		return connect.NewResponse(&webv1.CreateSessionResponse{SessionId: id}), nil
	}
	return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("no session product %q on this server (have chat%s)", name, joinNames(have)))
}

func joinNames(names []string) string {
	s := ""
	for _, n := range names {
		s += ", " + n
	}
	return s
}

// ResizeProcess resizes a terminal process of the session's App. An unknown
// source or process, or one that isn't a running terminal, is
// FailedPrecondition.
func (s *HostService) ResizeProcess(ctx context.Context, req *connect.Request[webv1.ResizeProcessRequest]) (*connect.Response[webv1.ResizeProcessResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := app.ResizeProcess(req.Msg.GetSource(), req.Msg.GetProcessId(), int(req.Msg.GetCols()), int(req.Msg.GetRows())); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&webv1.ResizeProcessResponse{}), nil
}

// WriteProcess sends the user's input to a process of the session's App. An
// unknown source or process, or one that has exited, is FailedPrecondition.
func (s *HostService) WriteProcess(ctx context.Context, req *connect.Request[webv1.WriteProcessRequest]) (*connect.Response[webv1.WriteProcessResponse], error) {
	app, err := s.appFor(ctx, req.Msg.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := app.WriteProcess(req.Msg.GetSource(), req.Msg.GetProcessId(), req.Msg.GetData()); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&webv1.WriteProcessResponse{}), nil
}

// ListSessions returns every conversation the server hosts, newest
// updated_at first, with each one's product, page, title, times, owner and
// status.
// With a store configured, it returns the durable roster merged with any
// live-only ids. The durable roster holds every persisted run id, so a
// restart still lists past sessions. Without a store, it returns the live
// in-memory roster. Both include the default.
//
// A page_size cuts the reply into pages. The server still reads the whole
// roster for each one, since stores don't order runs by updated_at.
//
// With WithIdentity it returns only the caller's sessions, even when
// sessions are private. With WithPrivateSessions alone it is refused.
func (s *HostService) ListSessions(ctx context.Context, req *connect.Request[webv1.ListSessionsRequest]) (*connect.Response[webv1.ListSessionsResponse], error) {
	sub, err := s.subject(ctx)
	if err != nil {
		return nil, err
	}
	if s.private && s.identity == nil {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("sessions are private on this server; the browser keeps its own list"))
	}
	if req.Msg.GetPageSize() < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("page_size is negative"))
	}
	infos := s.sessions.Sessions(ctx)
	if s.identity != nil {
		infos = slices.DeleteFunc(infos, func(i SessionInfo) bool { return i.Owner != sub })
	}
	infos, next, err := pageOf(infos, int(req.Msg.GetPageSize()), req.Msg.GetPageToken())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	resp := &webv1.ListSessionsResponse{NextPageToken: next}
	for _, info := range infos {
		resp.Sessions = append(resp.Sessions, s.sessionProto(info))
	}
	return connect.NewResponse(resp), nil
}

// SessionPath is the page that shows session id, such as
// "/code/sessions/coding-1a2b". It is empty when the session's product has no
// pages. It goes by the id alone, so the session needn't exist.
func (s *HostService) SessionPath(id string) string {
	base := ChatPath
	if name := productOf(id); name != "" {
		base = ""
		for _, p := range s.products {
			if p.Name == name {
				base = p.Path
			}
		}
	}
	if base == "" {
		return ""
	}
	return strings.TrimSuffix(base, "/") + "/sessions/" + url.PathEscape(id)
}

// sessionProto is a session as the RPCs return it.
func (s *HostService) sessionProto(info SessionInfo) *webv1.Session {
	sources := info.Sources
	if productOf(info.ID) == "" {
		sources = s.chatSources
	}
	return &webv1.Session{
		SessionId: info.ID,
		Product:   productOf(info.ID),
		Path:      s.SessionPath(info.ID),
		Title:     info.Title,
		CreatedAt: timestampOf(info.CreatedAt),
		UpdatedAt: timestampOf(info.UpdatedAt),
		Owner:     info.Owner,
		Status:    sessionStatuses[info.Activity],
		Sources:   sourceProtos(sources),
		Preset:    presetProto(info.Preset),
	}
}

func sourceProtos(ss []Source) []*webv1.SessionSource {
	var out []*webv1.SessionSource
	for _, s := range ss {
		out = append(out, &webv1.SessionSource{Id: s.ID, Name: s.Name, Detail: s.Detail, Branch: s.Branch})
	}
	return out
}

var sessionStatuses = map[host.Activity]webv1.SessionStatus{
	host.ActivityIdle:    webv1.SessionStatus_SESSION_STATUS_IDLE,
	host.ActivityRunning: webv1.SessionStatus_SESSION_STATUS_RUNNING,
	host.ActivityWaiting: webv1.SessionStatus_SESSION_STATUS_WAITING,
}

func timestampOf(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// ListProducts returns the default chat product, then each registered
// product in the order WithProduct added them. It needs no session and no
// signed-in user, so a page can show the picker before anything else. Sources
// can hold paths on the server's machine, so with WithIdentity only a
// signed-in caller gets them.
func (s *HostService) ListProducts(ctx context.Context, _ *connect.Request[webv1.ListProductsRequest]) (*connect.Response[webv1.ListProductsResponse], error) {
	resp := &webv1.ListProductsResponse{Products: []*webv1.ProductInfo{{Name: "chat", Path: ChatPath, Title: "Chat"}}}
	_, err := s.subject(ctx)
	for _, p := range s.products {
		info := &webv1.ProductInfo{Name: p.Name, Path: p.Path, Title: p.Title, Description: p.Description}
		if err == nil {
			info.Sources = sourceProtos(p.sources(ctx))
		}
		resp.Products = append(resp.Products, info)
	}
	if s.presets.List != nil {
		for _, p := range s.presets.List() {
			resp.Presets = append(resp.Presets, &webv1.Preset{Name: p.Name, Description: p.Description})
		}
	}
	return connect.NewResponse(resp), nil
}

// maxTitleRunes is the longest title UpdateSession takes.
const maxTitleRunes = 200

// UpdateSession changes the fields of a session that update_mask names. Only
// title can change. It must be one line without control characters, because a
// terminal prints it, and at most maxTitleRunes long. One bad field refuses
// the whole update. Under WithIdentity only the owner can update.
func (s *HostService) UpdateSession(ctx context.Context, req *connect.Request[webv1.UpdateSessionRequest]) (*connect.Response[webv1.UpdateSessionResponse], error) {
	id := req.Msg.GetSessionId()
	if (s.private || s.identity != nil) && id == "" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no session_id"))
	}
	if err := s.authorize(ctx, id); err != nil {
		return nil, err
	}
	paths := req.Msg.GetUpdateMask().GetPaths()
	if len(paths) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("update_mask names no field"))
	}
	for _, p := range paths {
		if p != "title" {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("update_mask: %q can't be changed, only title", p))
		}
	}
	title := strings.TrimSpace(req.Msg.GetSession().GetTitle())
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("title is longer than %d characters", maxTitleRunes))
	}
	if strings.ContainsFunc(title, unicode.IsControl) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("title must be one line without control characters"))
	}
	err := s.sessions.SetTitle(ctx, id, title)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", id))
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	info, ok := s.sessions.Info(ctx, id)
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", id))
	}
	return connect.NewResponse(&webv1.UpdateSessionResponse{Session: s.sessionProto(info)}), nil
}

// CloseSession closes the App for session_id and drops it from the roster. An
// unknown session_id is CodeNotFound.
func (s *HostService) CloseSession(ctx context.Context, req *connect.Request[webv1.CloseSessionRequest]) (*connect.Response[webv1.CloseSessionResponse], error) {
	if s.identity != nil && req.Msg.GetSessionId() == "" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no session_id"))
	}
	if err := s.authorize(ctx, req.Msg.GetSessionId()); err != nil {
		return nil, err
	}
	if !s.sessions.Close(req.Msg.GetSessionId()) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", req.Msg.GetSessionId()))
	}
	return connect.NewResponse(&webv1.CloseSessionResponse{}), nil
}

// DeleteSession removes a session for good (#544). It closes the App and
// deletes the session's run, through SessionManager.Delete. Under
// WithIdentity only the owner can delete. The errors map to codes:
// ErrSessionNotFound to NotFound, ErrDefaultSession to InvalidArgument, and
// agent.ErrRunDeleteUnsupported to Unimplemented.
func (s *HostService) DeleteSession(ctx context.Context, req *connect.Request[webv1.DeleteSessionRequest]) (*connect.Response[webv1.DeleteSessionResponse], error) {
	id := req.Msg.GetSessionId()
	if s.identity != nil && id == "" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no session_id"))
	}
	if err := s.authorize(ctx, id); err != nil {
		return nil, err
	}
	err := s.sessions.Delete(ctx, id)
	switch {
	case err == nil:
		return connect.NewResponse(&webv1.DeleteSessionResponse{}), nil
	case errors.Is(err, ErrSessionNotFound):
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("session %q not found", id))
	case errors.Is(err, ErrDefaultSession):
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, agent.ErrRunDeleteUnsupported):
		return nil, connect.NewError(connect.CodeUnimplemented, err)
	default:
		return nil, connect.NewError(connect.CodeInternal, err)
	}
}

// presetProto is a session's preset on the wire, or nil for the default.
func presetProto(name string) *webv1.Preset {
	if name == "" {
		return nil
	}
	return &webv1.Preset{Name: name}
}
