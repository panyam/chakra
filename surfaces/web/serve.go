package web

import (
	"net/http"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
)

// Handler builds the one mux the web surface serves. The server package's
// HostService handles the API under its proto service path, the frontend
// bundle sits under /static/, and addPages adds the pages. A page's shell loads the DockView + Solid frontend (E4, issue 1197) from
// /static, and that frontend calls the API. For the API with no pages, use
// server.Handler.
func Handler(app *host.App) http.Handler {
	return handlerFor(server.NewHostService(app))
}

// HandlerWithSessions is Handler for a multi-session server. It serves the same
// mux over a SessionManager, so one server hosts many concurrent conversations.
// An empty session_id routes to the manager's default session, and
// CreateSession creates more.
func HandlerWithSessions(mgr *SessionManager, opts ...Option) http.Handler {
	return handlerFor(server.NewHostServiceWithSessions(mgr, opts...))
}

func handlerFor(svc *server.HostService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(svc.Handler())
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticAssets()))))
	addPages(mux, svc)
	return mux
}
