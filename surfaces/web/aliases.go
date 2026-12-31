package web

import (
	"context"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/mcpkit/core"
)

// The server package has these now (#701). This package had them first, so
// the names here refer to the same types and values, and code that uses them
// keeps compiling. New code can import server directly.
type (
	// HostService is server.HostService.
	HostService = server.HostService
	// Option is server.Option.
	Option = server.Option
	// Profile is server.Profile.
	Profile = server.Profile
	// Identity is server.Identity.
	Identity = server.Identity
	// SessionBuilder is server.SessionBuilder.
	SessionBuilder = server.SessionBuilder
	// SessionManager is server.SessionManager.
	SessionManager = server.SessionManager
	// SessionSpec is server.SessionSpec.
	SessionSpec = server.SessionSpec
	// Source is server.Source.
	Source = server.Source
	// SessionInfo is server.SessionInfo.
	SessionInfo = server.SessionInfo
	// CreateRequest is server.CreateRequest.
	CreateRequest = server.CreateRequest
	// SubmitRequest is server.SubmitRequest.
	SubmitRequest = server.SubmitRequest
	// SubmitResponse is server.SubmitResponse.
	SubmitResponse = server.SubmitResponse
)

// These are the server package's constants.
const (
	DefaultSessionID = server.DefaultSessionID
	LabelOwner       = server.LabelOwner
	LabelSession     = server.LabelSession
	LabelSources     = server.LabelSources
	LabelTitle       = server.LabelTitle
)

// These are the server package's errors, so errors.Is matches either name.
var (
	ErrBadSource        = server.ErrBadSource
	ErrDefaultSession   = server.ErrDefaultSession
	ErrNoSessionFactory = server.ErrNoSessionFactory
	ErrReservedLabel    = server.ErrReservedLabel
	ErrSessionNotFound  = server.ErrSessionNotFound
)

// NewHostService is server.NewHostService.
func NewHostService(app *host.App) *HostService { return server.NewHostService(app) }

// NewHostServiceWithSessions is server.NewHostServiceWithSessions.
func NewHostServiceWithSessions(mgr *SessionManager, opts ...Option) *HostService {
	return server.NewHostServiceWithSessions(mgr, opts...)
}

// NewSessionManager is server.NewSessionManager.
func NewSessionManager(factory func(context.Context) (*host.App, error)) *SessionManager {
	return server.NewSessionManager(factory)
}

// NewSessionManagerWithStore is server.NewSessionManagerWithStore.
func NewSessionManagerWithStore(factory func(context.Context) (*host.App, error), store agent.RunStore) *SessionManager {
	return server.NewSessionManagerWithStore(factory, store)
}

// NewSessionManagerFor is server.NewSessionManagerFor.
func NewSessionManagerFor(factory func(context.Context, SessionSpec) (*host.App, error), store agent.RunStore) *SessionManager {
	return server.NewSessionManagerFor(factory, store)
}

// IdentityFromValidator is server.IdentityFromValidator.
func IdentityFromValidator(v core.AuthValidator) Identity { return server.IdentityFromValidator(v) }

// SubjectFrom is server.SubjectFrom.
func SubjectFrom(ctx context.Context) (subject string, ok bool) { return server.SubjectFrom(ctx) }

// WithIdentity is server.WithIdentity.
func WithIdentity(id Identity) Option { return server.WithIdentity(id) }

// WithPrivateSessions is server.WithPrivateSessions.
func WithPrivateSessions() Option { return server.WithPrivateSessions() }

// WithProfile is server.WithProfile.
func WithProfile(p Profile) Option { return server.WithProfile(p) }

// WithChatSources is server.WithChatSources.
func WithChatSources(sources ...Source) Option { return server.WithChatSources(sources...) }

// Links is server.Links.
type Links = server.Links

// WithLinks is server.WithLinks.
func WithLinks(l Links) Option { return server.WithLinks(l) }

// WithSessionBuilder is server.WithSessionBuilder.
func WithSessionBuilder(b SessionBuilder) Option { return server.WithSessionBuilder(b) }

// WithWatchWindow is server.WithWatchWindow.
func WithWatchWindow(d time.Duration) Option { return server.WithWatchWindow(d) }
