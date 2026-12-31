package server

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
)

// shown are the types that a browser may show from a blob's own address. A
// browser downloads every other type, so a tool can't put a page on this
// server. SVG is not here, since a browser runs the scripts of one that it
// opens as a page. An <img> shows it either way.
var shown = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true, "image/bmp": true,
	"audio/mpeg": true, "audio/wav": true, "audio/ogg": true, "audio/mp4": true, "audio/webm": true, "audio/flac": true,
	"video/mp4": true, "video/webm": true, "video/ogg": true,
}

// serveBlob sends one of a session's blobs (App.Blob). The caller says the
// type, since a blob is only bytes. A wrong type can't do harm: the response
// says not to guess another one, and lets nothing run.
//
// The hash decides the bytes, so a browser may keep them for good. private
// keeps them out of a shared proxy.
func (s *HostService) serveBlob(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	app, err := s.appFor(r.Context(), r.URL.Query().Get("session_id"))
	if err != nil {
		http.Error(w, err.Error(), httpStatus(err))
		return
	}
	if agent.CheckBlobHash(hash) != nil {
		http.Error(w, "that isn't a blob's hash", http.StatusBadRequest)
		return
	}
	got, err := app.Blob(r.Context(), hash)
	if err != nil {
		http.Error(w, "the file can't be read", http.StatusInternalServerError)
		return
	}
	if !got.Found {
		http.Error(w, "this session has no such file", http.StatusNotFound)
		return
	}
	defer got.Body.Close()

	kind, _, err := mime.ParseMediaType(r.URL.Query().Get("type"))
	if err != nil {
		kind = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("ETag", strconv.Quote(hash))
	if !shown[kind] {
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName(hash, kind)))
	}
	if body, ok := got.Body.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "", time.Time{}, body)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(got.Size, 10))
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, got.Body)
	}
}

// extensions has the usual ending of the types worth one. mime's own list
// depends on the machine, and has .ehtml for a web page.
var extensions = map[string]string{
	"image/svg+xml": ".svg", "application/pdf": ".pdf", "text/html": ".html", "application/zip": ".zip", "application/gzip": ".gz",
	"application/json": ".json", "text/plain": ".txt", "text/csv": ".csv", "text/markdown": ".md",
}

// fileName names a download by the start of its hash.
func fileName(hash, kind string) string {
	return strings.TrimPrefix(hash, "sha256:")[:12] + extensions[kind]
}

// httpStatus is the status for an error that appFor returned.
func httpStatus(err error) int {
	switch connect.CodeOf(err) {
	case connect.CodeNotFound:
		return http.StatusNotFound
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	case connect.CodePermissionDenied:
		return http.StatusForbidden
	case connect.CodeFailedPrecondition:
		return http.StatusPreconditionFailed
	}
	return http.StatusInternalServerError
}
