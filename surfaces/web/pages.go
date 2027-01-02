package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/panyam/chakra/server"
)

// product is a kind of session with pages of its own. Name is its server.Product's, or
// "" for chat. Base is where its pages are, such as "/code/".
type product struct {
	Name, Base string
}

// productsOf lists chat, then each product that has a Path.
func productsOf(svc *server.HostService) []product {
	out := []product{{Base: server.ChatPath}}
	for _, p := range svc.Products() {
		if p.Path != "" {
			out = append(out, product{Name: p.Name, Base: strings.TrimSuffix(p.Path, "/") + "/"})
		}
	}
	return out
}

// addPages serves each product's list of sessions at {base}sessions and each
// session at {base}sessions/{id} (#728). "/" lists the products, or goes
// straight to the sessions of the only one.
func addPages(mux *http.ServeMux, svc *server.HostService) {
	products := productsOf(svc)
	if len(products) == 1 {
		mux.HandleFunc("/{$}", redirectTo(products[0].Base+"sessions"))
	} else {
		mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
			writeShell(w, r, shellData{Page: "home"})
		})
	}
	for _, p := range products {
		mux.HandleFunc(p.Base+"{$}", redirectTo(p.Base+"sessions"))
		mux.HandleFunc(p.Base+"sessions", func(w http.ResponseWriter, r *http.Request) {
			writeShell(w, r, shellData{Page: "list", Product: p.Name, Base: p.Base})
		})
		mux.HandleFunc(p.Base+"sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if page := pageOf(svc, id); !strings.HasPrefix(page, p.Base+"sessions/") {
				redirectTo(page)(w, r)
				return
			}
			writeShell(w, r, shellData{Page: "session", Product: p.Name, Base: p.Base, Session: id})
		})
	}
}

// pageOf is the page for session id. Chat shows a session whose product has
// no pages.
func pageOf(svc *server.HostService, id string) string {
	if page := svc.SessionPath(id); page != "" {
		return page
	}
	return server.ChatPath + "sessions/" + url.PathEscape(id)
}

// redirectTo sends the browser to path and keeps the query, which can hold
// ?layout=.
func redirectTo(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		to := path
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusFound)
	}
}
