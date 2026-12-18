package connection

import (
	"fmt"
	"net/http"
)

// TokenSource supplies the bearer token for each request to a connection
// whose credential expires, such as a Microsoft Entra ID token (#546). It has
// the shape of mcpkit's core.TokenSource and oneauth's
// outbound.AccessTokenSource, so either fits.
//
// Token is called before every request, so it should return a cached token
// and fetch a new one only near expiry. A source that can also drop its cached
// token implements Invalidator, and BearerClient calls it after a 401.
type TokenSource interface {
	Token() (string, error)
}

// Invalidator drops a TokenSource's cached token, so the next Token fetches a
// fresh one. Say the identity provider revokes a token before it expires. The
// gateway answers 401, and only a fresh token gets the request through.
type Invalidator interface {
	Invalidate()
}

// BearerClient returns a client that sends "Authorization: Bearer <token>"
// from tokens on every request, replacing any Authorization the request had.
// base is the client to wrap, and nil means http.DefaultClient.
//
// After a 401 it invalidates the token when tokens implements Invalidator,
// and resends the request once with a fresh one. It resends only a request
// whose body can be read again (http.Request.GetBody), which every provider's
// request has. A second 401 goes back to the caller.
func BearerClient(tokens TokenSource, base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	next := base.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = &bearerTransport{tokens: tokens, next: next}
	return &c
}

type bearerTransport struct {
	tokens TokenSource
	next   http.RoundTripper
}

func (b *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := b.send(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	inv, ok := b.tokens.(Invalidator)
	if !ok || (req.Body != nil && req.GetBody == nil) {
		return resp, nil
	}
	inv.Invalidate()
	retry := req.Clone(req.Context())
	if req.Body != nil {
		body, err := req.GetBody()
		if err != nil {
			return resp, nil
		}
		retry.Body = body
	}
	resp.Body.Close()
	return b.send(retry)
}

// send adds the token to a copy of req, since a RoundTripper must not change
// the request it was given.
func (b *bearerTransport) send(req *http.Request) (*http.Response, error) {
	tok, err := b.tokens.Token()
	if err != nil {
		return nil, fmt.Errorf("connection: bearer token: %w", err)
	}
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	return b.next.RoundTrip(r)
}

// StaticToken is a TokenSource that always returns the same token, such as a
// Databricks personal access token.
type StaticToken string

// Token returns t.
func (t StaticToken) Token() (string, error) { return string(t), nil }
