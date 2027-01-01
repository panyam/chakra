package helpdesk

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/panyam/mcpkit/core"
	extauth "github.com/panyam/mcpkit/ext/auth"
	"github.com/panyam/oneauth/apiauth"
	"github.com/panyam/oneauth/client"
	oacore "github.com/panyam/oneauth/core"
	"github.com/panyam/oneauth/keys"
	"github.com/panyam/oneauth/outbound"
	"github.com/panyam/oneauth/outbound/exchange"
	"github.com/panyam/oneauth/utils"
)

// AgentID is the agent's client id at the sign-in server. It is the actor in
// every token the helpdesk gets, and the audit's actingAs.
const AgentID = "support-agent"

const (
	tokenPath = "/api/token"
	jwksPath  = "/.well-known/jwks.json"
)

// SignIn is a local oneauth server that the desk's people sign in with. Say
// Maya asks the agent for a refund. Her login token is for the agent's app, and
// the helpdesk refuses it. The agent exchanges it for a token that works only
// at the helpdesk, with Maya as the subject and the agent as the actor
// (RFC 8693).
type SignIn struct {
	url    string
	secret string
	oa     *apiauth.OneAuth
	key    *ecdsa.PrivateKey
	kid    string
	jwks   http.Handler
}

// NewSignIn makes a sign-in server for url, the scheme and host it will be
// reached at. Each one signs with a new key. Tokens last for ttl.
func NewSignIn(url string, ttl time.Duration) (*SignIn, error) {
	ctx := context.Background()
	privPEM, pubPEM, err := utils.GenerateECDSAKeyPair()
	if err != nil {
		return nil, err
	}
	key, err := jwt.ParseECPrivateKeyFromPEM(privPEM)
	if err != nil {
		return nil, err
	}
	kid, err := utils.ComputeKid(&key.PublicKey, "ES256")
	if err != nil {
		return nil, err
	}
	s := &SignIn{url: url, secret: rand.Text(), key: key, kid: kid}

	// The agent is the only client, and its secret proves who it is.
	store, apps := keys.NewInMemoryKeyStore(), oacore.NewInMemoryAppStore()
	for _, rec := range []*keys.KeyRecord{
		{ClientID: url, Key: pubPEM, Algorithm: "ES256", Kid: kid},
		{ClientID: AgentID, Key: []byte(s.secret), Algorithm: "HS256"},
	} {
		if _, err := store.PutKey(ctx, &keys.PutKeyRequest{Record: rec}); err != nil {
			return nil, err
		}
	}
	if _, err := apps.SaveApp(ctx, &oacore.SaveAppRequest{App: &oacore.AppRegistration{
		ClientID: AgentID, SigningAlg: "HS256", TokenEndpointAuthMethod: "client_secret_post",
	}}); err != nil {
		return nil, err
	}
	s.jwks = &keys.JWKSHandler{KeyStore: store}
	s.oa = apiauth.NewOneAuth(apiauth.OneAuthConfig{
		KeyStore: store, AppStore: apps,
		SigningKey: key, VerifyKey: &key.PublicKey, SigningAlg: "ES256",
		Issuer: url, Audience: AgentID, AccessExpiry: ttl,
		AllowedResources:    []string{s.desk()},
		ExchangeOwnTokens:   true,
		TokenExchangePolicy: agentMayAct,
	})
	return s, nil
}

// agentMayAct lets the agent, and nobody else, act for the person who signed
// in to it.
func agentMayAct(_ context.Context, req *apiauth.TokenExchangePolicyRequest) (*apiauth.TokenExchangePolicyResponse, error) {
	ok := req.ClientID == AgentID && req.Actor != nil && req.Actor.Subject == AgentID
	return &apiauth.TokenExchangePolicyResponse{Allowed: ok, Reason: "only the support agent acts for a user"}, nil
}

// desk is the helpdesk's address, and the audience of its tokens.
func (s *SignIn) desk() string { return s.url + "/mcp" }

// Mount serves the token endpoint and the public key on mux.
func (s *SignIn) Mount(mux *http.ServeMux) {
	mux.Handle("POST "+tokenPath, apiauth.NewTokenEndpointHandler(s.oa))
	mux.Handle("GET "+jwksPath, s.jwks)
}

// Validator is the helpdesk's check on its callers' tokens: signed by this
// server, for the helpdesk, and not expired.
func (s *SignIn) Validator() core.AuthValidator {
	return extauth.NewJWTValidator(extauth.JWTConfig{JWKSURL: s.url + jwksPath, Issuer: s.url, Audience: s.desk()})
}

// login is the token the agent's app holds after user signs in. It stands in
// for the browser part of a real sign-in.
func (s *SignIn) login(ctx context.Context, user string) (string, error) {
	if !slices.Contains([]string{Maya, Omar, Priya}, user) {
		return "", fmt.Errorf("helpdesk: nobody called %q works here", user)
	}
	resp, err := s.oa.Issuer.CreateAccessToken(ctx, &apiauth.CreateAccessTokenRequest{Subject: user, ClientID: AgentID})
	if err != nil {
		return "", err
	}
	return resp.Token, nil
}

// DeskTokens signs user in and returns the agent's tokens for the helpdesk on
// their behalf. It exchanges again shortly before each one expires.
func (s *SignIn) DeskTokens(user string) (core.TokenSource, error) {
	return s.exchanged(func(ctx context.Context) (string, error) { return s.login(ctx, user) })
}

func (s *SignIn) exchanged(subject func(context.Context) (string, error)) (core.TokenSource, error) {
	c := client.NewAuthClient(s.url, nil, client.WithTokenEndpoint(tokenPath))
	src, err := exchange.New(exchange.Config{
		Client: c, ClientID: AgentID, ClientSecret: s.secret,
		Subject: subject,
		// The agent's own token puts it in the new token's act claim.
		Actor: func(ctx context.Context) (string, error) {
			cred, err := c.ClientCredentials(ctx, &client.ClientCredentialsRequest{ClientID: AgentID, ClientSecret: s.secret})
			if err != nil {
				return "", err
			}
			return cred.AccessToken, nil
		},
		Audience: s.desk(),
	})
	if err != nil {
		return nil, err
	}
	return outbound.AccessTokenSource{Source: src}, nil
}
