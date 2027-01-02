package server

import (
	"net/http"
	"slices"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/chakra/server/internal/wire"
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
// pass to http.ServeMux.Handle beside a surface's own pages. A session's
// images and files are under the same path, at blobs/{hash}, so whatever guards
// the RPCs guards them too. The handler
// resolves the caller when WithIdentity is set. A service with an identity
// that is mounted any other way refuses every call.
func (s *HostService) Handler() (string, http.Handler) {
	path, rpc := webv1connect.NewHostServiceHandler(s)
	mux := http.NewServeMux()
	mux.Handle(path, rpc)
	mux.HandleFunc("GET "+wire.BlobPath+"{hash}", s.serveBlob)
	var h http.Handler = mux
	if s.identity != nil {
		h = withCaller(s.identity, h)
	}
	return path, h
}

// Products returns the products added with WithProduct, in order. A surface
// with pages serves one at each product's Path. The default chat session
// isn't in the list.
func (s *HostService) Products() []Product {
	return slices.Clone(s.products)
}
