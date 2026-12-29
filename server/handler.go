package server

import (
	"net/http"
	"slices"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
)

// Handler serves HostService for one App, as the default session. It serves
// the API alone, with no pages. CreateSession is unavailable, because there
// is no factory to build another App.
//
// Connect server-streaming (Watch) uses the Connect protocol, which supports
// server streams over HTTP/1.1. So local dev needs no h2c, and a production
// deployment behind HTTP/2 works unchanged.
func Handler(app *host.App) http.Handler {
	return apiOnly(NewHostService(app))
}

// HandlerWithSessions is Handler for a multi-session server. It serves the
// API over a SessionManager, so one server hosts many concurrent
// conversations. An empty session_id routes to the manager's default
// session, and CreateSession creates more.
func HandlerWithSessions(mgr *SessionManager, opts ...Option) http.Handler {
	return apiOnly(NewHostServiceWithSessions(mgr, opts...))
}

func apiOnly(svc *HostService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(svc.Handler())
	return mux
}

// Handler returns the path the RPCs are served under and their handler, to
// pass to http.ServeMux.Handle beside a surface's own pages. The handler
// resolves the caller when WithIdentity is set. A service with an identity
// that is mounted any other way refuses every call.
func (s *HostService) Handler() (string, http.Handler) {
	path, h := webv1connect.NewHostServiceHandler(s)
	if s.identity != nil {
		h = withCaller(s.identity, h)
	}
	return path, h
}

// Profiles returns the profiles added with WithProfile, in order. A surface
// with pages serves one at each profile's Path. The default chat session
// isn't in the list.
func (s *HostService) Profiles() []Profile {
	return slices.Clone(s.profiles)
}
