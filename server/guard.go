package server

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
	"github.com/panyam/servicekit/middleware"
)

// connectPrefix is the path every HostService RPC is served under.
const connectPrefix = "/" + webv1connect.HostServiceName + "/"

// GuardOptions says who may call the API behind Guard.
type GuardOptions struct {
	// Token, when set, is required on every API call, in the X-Agentweb-Token
	// header or as a bearer token. Empty lets anyone call who passes the
	// origin check, so set it whenever others can reach the server.
	Token string
	// AllowOrigins are the origins, besides localhost, whose pages may call
	// the API, such as mymac.local or *.example.com. A page this server
	// served at an IP address needs no entry. An empty string or a bare * is
	// ignored.
	AllowOrigins []string
}

// Guard puts next, a mux that serves HostService, behind an origin check and
// a token check, and answers CORS for the allowed origins. A page on another
// site gets 403, and a call with a missing or wrong token gets 401. Both
// checks cover only the API, so pages and static files stay public. A
// command-line client sends no Origin, and passes when the Host it calls is
// localhost, an IP address or an allowed origin.
func Guard(next http.Handler, o GuardOptions) http.Handler {
	checker := newOriginChecker(o.AllowOrigins...)
	return corsFor(checker, originGuard(checker, tokenGuard(o.Token, next)))
}

// tokenHeader carries the access token on every HostService call.
const tokenHeader = "X-Agentweb-Token"

// tokenGuard requires token in tokenHeader on every HostService call, when a
// token is set. The origin guard only stops other sites' pages; a script can
// send any Origin it likes, so a server anyone can reach needs this too. The
// shell and static assets are still public, because the page has to load
// before it can ask for the token. An empty token disables the guard.
func tokenGuard(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, connectPrefix) && !hasToken(r, want) {
			// Connect clients read the code from this JSON body.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthenticated","message":"missing or wrong access token"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hasToken reports whether r carries want in tokenHeader or as a bearer
// token. <chakra-chat> sends both, and a script may send either.
func hasToken(r *http.Request, want []byte) bool {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), want) == 1 {
		return true
	}
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(bearer), want) == 1
}

// originGuard rejects HostService calls from a browser page on another site.
// Without it, any page the user visits could drive the agent through
// localhost, and so run its tools. servicekit's RequireOrigin has the rule,
// which also stops DNS rebinding. sameAddress adds the pages opened by IP
// address, so a phone on the same network needs no --allow-origin. The guard
// covers only the Connect API. The shell and its static assets are public and
// change nothing.
func originGuard(checker *middleware.OriginChecker, next http.Handler) http.Handler {
	api := middleware.RequireOrigin(checker, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "origin not allowed; start agentweb with --allow-origin to permit it", http.StatusForbidden)
	}))(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, connectPrefix) && !sameAddress(r) {
			api.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameAddress reports whether r calls an IP address, from a page at that same
// address and port or from a client that sends no Origin. DNS rebinding points
// an attacker's hostname at this server, so Host then has the hostname and
// never an IP address.
func sameAddress(r *http.Request) bool {
	host := (&url.URL{Host: r.Host}).Hostname()
	if net.ParseIP(host) == nil {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// corsFor lets a page on an allowed origin call the API and load the static
// bundle across origins, as the <chakra-chat> element does from a page that
// agentweb didn't serve (#314). It uses the origin guard's own allowlist, so
// it widens nothing the guard refuses. It answers a preflight itself, before
// the token guard, because a browser sends no custom headers on a preflight.
// A call from an origin off the list gets no CORS headers, so the browser
// blocks the response, and the origin guard still refuses the call.
func corsFor(checker *middleware.OriginChecker, next http.Handler) http.Handler {
	return middleware.CORS(checker,
		middleware.CORSAllowMethods("GET", "POST", "OPTIONS"),
		middleware.CORSAllowHeaders("Content-Type", "Connect-Protocol-Version", "Connect-Timeout-Ms", tokenHeader, "Authorization"),
		middleware.CORSExposeHeaders("Grpc-Status", "Grpc-Message"),
	)(next)
}

// newOriginChecker builds the allowlist. localhost is always on it, because
// the main client is a page loaded from localhost.
func newOriginChecker(allowed ...string) *middleware.OriginChecker {
	origins := []string{"localhost"}
	for _, o := range allowed {
		if o = strings.TrimSpace(o); o != "" && o != "*" {
			origins = append(origins, o)
		}
	}
	return middleware.NewOriginChecker(origins)
}
