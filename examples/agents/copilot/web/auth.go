package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/panyam/mcpkit/experimental/ext/rooms"
	extauth "github.com/panyam/mcpkit/ext/auth"
	"github.com/panyam/oneauth/keys"
	"github.com/panyam/oneauth/utils"
)

// devIssuer is the example's stand-in for an authorization server. It runs on
// the app origin, signs with an ES256 key it makes at startup, and serves the
// public half at /.well-known/jwks.json. Both origins check its tokens
// against that JWKS.
//
// It mints two kinds of token. A login token has the agent origin as its
// audience, and the page sends it on every HostService call. A server token
// has the app's /mcp as its audience, and the agent sends it when it acts for
// that user. The agent never forwards the login token to /mcp, since MCP
// forbids token passthrough. In production a real authorization server issues
// the login token, and the agent exchanges it for a server token (RFC 8693).
// Here the agent asks the issuer directly, since both run in one process.
type devIssuer struct {
	url   string
	key   *ecdsa.PrivateKey
	kid   string
	store *keys.InMemoryKeyStore
}

// jwksPath is where the app origin serves devIssuer's public key.
const jwksPath = "/.well-known/jwks.json"

// loginTTL is how long a login token lasts. A page reloaded after that asks
// for a new one.
const loginTTL = time.Hour

// serverTokenTTL is how long a server token lasts. userTokens mints a fresh
// one shortly before it runs out.
const serverTokenTTL = 15 * time.Minute

// newDevIssuer makes a key for an issuer at url, the app origin.
func newDevIssuer(url string) (*devIssuer, error) {
	privPEM, pubPEM, err := utils.GenerateECDSAKeyPair()
	if err != nil {
		return nil, err
	}
	key, err := jwt.ParseECPrivateKeyFromPEM(privPEM)
	if err != nil {
		return nil, err
	}
	kid, err := utils.ComputeKid(key, "ES256")
	if err != nil {
		return nil, err
	}
	store := keys.NewInMemoryKeyStore()
	rec := &keys.KeyRecord{ClientID: "copilot-dev", Key: pubPEM, Algorithm: "ES256", Kid: kid}
	if _, err := store.PutKey(context.Background(), &keys.PutKeyRequest{Record: rec}); err != nil {
		return nil, err
	}
	return &devIssuer{url: url, key: key, kid: kid, store: store}, nil
}

// mint signs a token for subject with audience aud, good for ttl. scopes go
// in its scope claim, space-separated.
func (d *devIssuer) mint(subject, aud string, ttl time.Duration, scopes ...string) (string, time.Time, error) {
	now := time.Now()
	exp := now.Add(ttl)
	claims := jwt.MapClaims{
		"iss": d.url, "sub": subject, "aud": aud,
		"iat": now.Unix(), "exp": exp.Unix(),
	}
	if len(scopes) > 0 {
		claims["scope"] = strings.Join(scopes, " ")
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = d.kid
	signed, err := tok.SignedString(d.key)
	return signed, exp, err
}

// jwks serves the issuer's public key.
func (d *devIssuer) jwks() http.Handler { return &keys.JWKSHandler{KeyStore: d.store} }

// validator checks a token from this issuer for audience aud. It fetches the
// JWKS on first use, so the app origin must be listening by then.
func (d *devIssuer) validator(aud string) *extauth.JWTValidator {
	return extauth.NewJWTValidator(extauth.JWTConfig{JWKSURL: d.url + jwksPath, Issuer: d.url, Audience: aud})
}

// serverScopes are what an agent's token needs on the bridge: joining the
// room, and calling the page's read-only and acting tools. Without them the
// bridge answers 403 insufficient scope.
var serverScopes = []string{rooms.ScopeRoomsAttach, rooms.ScopePagesRead, rooms.ScopePagesAct}

// userTokens is a server token source for one user. The host calls Token
// before each request to the server. It mints a new token when the last one
// has less than a minute left.
type userTokens struct {
	issuer   *devIssuer
	subject  string
	audience string

	mu  sync.Mutex
	tok string
	exp time.Time
}

func (u *userTokens) Token() (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.tok != "" && time.Until(u.exp) > time.Minute {
		return u.tok, nil
	}
	tok, exp, err := u.issuer.mint(u.subject, u.audience, serverTokenTTL, serverScopes...)
	if err != nil {
		return "", err
	}
	u.tok, u.exp = tok, exp
	return tok, nil
}

// userCookie holds the signed-in user's name on the app origin.
const userCookie = "copilot_user"

// userName limits a dev login to a short plain name, since the name becomes
// a token subject and appears in the page.
var userName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// errNotSignedIn refuses a request with no login.
var errNotSignedIn = errors.New("not signed in: open /login?user=NAME")

// userOf is the signed-in user on an app-origin request.
func userOf(r *http.Request) (string, error) {
	c, err := r.Cookie(userCookie)
	if err != nil || !userName.MatchString(c.Value) {
		return "", errNotSignedIn
	}
	return c.Value, nil
}

// login signs the browser in as ?user=NAME, with no password, and goes back
// to the board. It is a dev login: anyone can pick any name.
func login(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("user")
	if !userName.MatchString(name) {
		http.Error(w, "user must be a short lowercase name, such as ?user=alice", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: userCookie, Value: name, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// logout clears the login and goes back to the sign-in form.
func logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: userCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
