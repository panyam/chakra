// Package hostclient is the Go client for a chakra server (HostService). A
// terminal, a script or a test uses it to drive a session that runs in another
// process, and to watch it as host.HostEvent values, the same type an
// in-process host.Observer gets.
//
//	c := hostclient.New("http://localhost:8090", hostclient.Options{Token: token})
//	s := c.Session(id)
//	go s.Events(ctx, hostclient.EventOptions{Event: render})
//	_, err := s.Submit(ctx, "fix the failing test", hostclient.SubmitOptions{})
//
// Connections drop. Events resumes where it stopped, and Submit sends its
// message again under the same id, so the turn runs once. The other calls
// return the error, since repeating a slash command could run it twice.
package hostclient

import (
	"context"
	"math"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
)

// Options configures a Client. The zero value calls a server that needs no
// token.
type Options struct {
	// Token is the server's access token, or a token that names the user on a
	// server with WithIdentity. It goes on every call.
	Token string

	// HTTPClient sends the requests. Nil uses one of the Client's own. It
	// must have no Timeout, because Events holds one request open for the
	// life of the session and Submit for the length of a turn.
	HTTPClient connect.HTTPClient

	// RetryDelay is how long to wait before the nth attempt in a row to reach
	// the server again, counting from 1. Nil waits half a second, doubling up
	// to ten.
	RetryDelay func(attempt int) time.Duration
}

// Client calls one server. It is safe for concurrent use.
type Client struct {
	rpc   webv1connect.HostServiceClient
	delay func(int) time.Duration
}

// New returns a client for the server at baseURL, such as
// http://localhost:8090. It makes no call, so a wrong address shows on the
// first one.
func New(baseURL string, o Options) *Client {
	hc := o.HTTPClient
	if hc == nil {
		hc = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
	}
	delay := o.RetryDelay
	if delay == nil {
		delay = backoff
	}
	var opts []connect.ClientOption
	if o.Token != "" {
		opts = append(opts, connect.WithInterceptors(bearer(o.Token)))
	}
	return &Client{rpc: webv1connect.NewHostServiceClient(hc, baseURL, opts...), delay: delay}
}

func backoff(attempt int) time.Duration {
	return min(500*time.Millisecond<<min(attempt-1, 5), 10*time.Second)
}

// RPC returns the generated client, with the same token and connection, for
// the calls this package doesn't wrap.
func (c *Client) RPC() webv1connect.HostServiceClient { return c.rpc }

// CreateOptions says what kind of session to create.
type CreateOptions struct {
	// Profile is one of the server's session profiles, such as "coding".
	// Empty is its default.
	Profile string
	// Provider is the model endpoint and key for the session, on a server
	// where each client brings its own (agentweb --byok). Nil elsewhere.
	Provider *webv1.ProviderSpec
}

// CreateSession starts a session on the server and returns it.
func (c *Client) CreateSession(ctx context.Context, o CreateOptions) (*Session, error) {
	resp, err := c.rpc.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Profile: o.Profile, Provider: o.Provider}))
	if err != nil {
		return nil, err
	}
	return c.Session(resp.Msg.GetSessionId()), nil
}

// SessionInfo is one session in the server's list.
type SessionInfo struct {
	ID string
	// Profile is the kind of session, empty for the default one.
	Profile string
	// Title starts as the first line of the first message.
	Title string
	// Owner is the user who created the session, on a server that has users.
	Owner string
	// CreatedAt and UpdatedAt are zero when the server doesn't know them.
	CreatedAt, UpdatedAt time.Time
	// Activity says if the session is idle, running a turn, or waiting for
	// someone to answer. It is empty on a server that doesn't report it.
	Activity host.Activity
}

// ListSessionsOptions says which sessions ListSessions returns.
type ListSessionsOptions struct {
	// Limit is the most sessions to return. Zero returns all of them.
	Limit int
	// After is SessionPage.Next from the page before. Empty starts from the
	// most recently used session.
	After string
}

// SessionPage is one page of the server's sessions.
type SessionPage struct {
	Sessions []SessionInfo
	// Next gets the next page, as ListSessionsOptions.After. It is empty on
	// the last page.
	Next string
}

// ListSessions returns one page of the server's sessions, most recently used
// first. A session used between two pages moves to the front, so the later
// pages leave it out. On a server that has users, it lists the caller's own.
func (c *Client) ListSessions(ctx context.Context, o ListSessionsOptions) (SessionPage, error) {
	resp, err := c.rpc.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{PageSize: int32(min(o.Limit, math.MaxInt32)), PageToken: o.After}))
	if err != nil {
		return SessionPage{}, err
	}
	page := SessionPage{Next: resp.Msg.GetNextPageToken()}
	for _, s := range resp.Msg.GetSessions() {
		page.Sessions = append(page.Sessions, sessionInfo(s))
	}
	return page, nil
}

// Sessions lists all the server's sessions, most recently used first. On a server
// that has users, it lists the caller's own.
func (c *Client) Sessions(ctx context.Context) ([]SessionInfo, error) {
	page, err := c.ListSessions(ctx, ListSessionsOptions{})
	return page.Sessions, err
}

func sessionInfo(s *webv1.Session) SessionInfo {
	info := SessionInfo{ID: s.GetSessionId(), Profile: s.GetProfile(), Title: s.GetTitle(), Owner: s.GetOwner(), Activity: activities[s.GetStatus()]}
	if t := s.GetCreatedAt(); t != nil {
		info.CreatedAt = t.AsTime()
	}
	if t := s.GetUpdatedAt(); t != nil {
		info.UpdatedAt = t.AsTime()
	}
	return info
}

var activities = map[webv1.SessionStatus]host.Activity{
	webv1.SessionStatus_SESSION_STATUS_IDLE:    host.ActivityIdle,
	webv1.SessionStatus_SESSION_STATUS_RUNNING: host.ActivityRunning,
	webv1.SessionStatus_SESSION_STATUS_WAITING: host.ActivityWaiting,
}

// Session returns the session with this id. It makes no call, so an unknown
// id shows on the first one, as connect.CodeNotFound. An empty id is the
// server's default session.
func (c *Client) Session(id string) *Session { return &Session{c: c, id: id} }

// bearer puts the token on every call, in the header server.Guard reads and
// as a bearer token, which a WithIdentity function reads.
type bearer string

func (b bearer) set(h http.Header) {
	h.Set("X-Agentweb-Token", string(b))
	h.Set("Authorization", "Bearer "+string(b))
}

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		b.set(req.Header())
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		b.set(conn.RequestHeader())
		return conn
	}
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}
