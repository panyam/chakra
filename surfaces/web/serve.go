package web

import (
	"net/http"

	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/goapplib/compress"
	"github.com/panyam/goapplib/static"
)

// staticFiles holds each compressed file for every handler in the process.
var staticFiles = static.FileServer(http.FS(staticAssets()), static.Options{
	Encoders: []compress.Encoder{compress.Brotli(9, 0), compress.Gzip(9)},
	Hashed:   static.HashedName,
})

// staticHandler serves the bundle. A browser keeps the chunks with a hash in
// their name, and asks whether app.js and the other files changed.
//
// Every answer varies by origin. A page on another origin can load
// chakra-chat.js, and the CORS layer adds its headers only to a request with an
// Origin. A plain fetch from agentweb's own page has none. Without Vary, a
// browser could give the other page that copy, and then block it.
func staticHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		staticFiles.ServeHTTP(w, r)
	})
}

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
	mux.Handle("/static/", http.StripPrefix("/static/", staticHandler()))
	addPages(mux, svc)
	return mux
}
