package helpdesk

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/oneauth/apiauth"
	"github.com/panyam/oneauth/utils"
)

// signIn starts a sign-in server on mux's own address.
func signIn(t *testing.T) (*SignIn, *http.ServeMux) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, err := NewSignIn(srv.URL, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s.Mount(mux)
	return s, mux
}

func deskToken(t *testing.T, s *SignIn, user string) string {
	t.Helper()
	src, err := s.DeskTokens(user)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := src.Token()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// check runs the helpdesk's validator on a request with token.
func check(s *SignIn, token string) (*core.Claims, error) {
	v := s.Validator()
	r := httptest.NewRequest("POST", s.desk(), nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if err := v.Validate(r); err != nil {
		return nil, err
	}
	return v.(core.ClaimsProvider).Claims(r), nil
}

// sign makes a token that the helpdesk accepts, changed by with.
func sign(t *testing.T, s *SignIn, key any, with jwt.MapClaims) string {
	t.Helper()
	claims := jwt.MapClaims{"iss": s.url, "sub": Maya, "aud": s.desk(), "exp": time.Now().Add(time.Hour).Unix()}
	maps.Copy(claims, with)
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = s.kid
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestTheHelpdeskSeesTheUserAndTheAgent(t *testing.T) {
	s, _ := signIn(t)
	for _, user := range []string{Maya, Omar, Priya} {
		claims, err := check(s, deskToken(t, s, user))
		if err != nil {
			t.Fatal(err)
		}
		act, _ := claims.Extra["act"].(map[string]any)
		if claims.Subject != user || act["sub"] != AgentID {
			t.Errorf("%s: subject %q, act %v", user, claims.Subject, claims.Extra["act"])
		}
	}
}

// refusedTokens are the tokens the helpdesk must turn away.
func refusedTokens(t *testing.T, s *SignIn) map[string]string {
	t.Helper()
	login, err := s.login(t.Context(), Maya)
	if err != nil {
		t.Fatal(err)
	}
	privPEM, _, err := utils.GenerateECDSAKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	other, err := jwt.ParseECPrivateKeyFromPEM(privPEM)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"the login token":  login,
		"another server's": sign(t, s, s.key, jwt.MapClaims{"aud": s.url + "/billing"}),
		"an expired one":   sign(t, s, s.key, jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()}),
		"a forged one":     sign(t, s, other, nil),
		"another issuer's": sign(t, s, s.key, jwt.MapClaims{"iss": "https://elsewhere.example"}),
		"not a token":      "token-maya",
	}
}

func TestTheHelpdeskRefusesOtherTokens(t *testing.T) {
	s, _ := signIn(t)
	if _, err := check(s, sign(t, s, s.key, nil)); err != nil {
		t.Fatalf("the unchanged token is refused, so this test shows nothing: %v", err)
	}
	for name, tok := range refusedTokens(t, s) {
		if _, err := check(s, tok); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheAgentCannotExchangeAnotherAppsToken(t *testing.T) {
	s, _ := signIn(t)
	for _, app := range []string{AgentID, "another-app"} {
		src, err := s.exchanged(func(ctx context.Context) (string, error) {
			resp, err := s.oa.Issuer.CreateAccessToken(ctx, &apiauth.CreateAccessTokenRequest{Subject: Maya, ClientID: app, Audience: []string{app}})
			if err != nil {
				return "", err
			}
			return resp.Token, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := src.Token(); (err == nil) != (app == AgentID) {
			t.Errorf("a token issued to %s: %v", app, err)
		}
	}
}

func TestAStrangerCannotSignIn(t *testing.T) {
	s, _ := signIn(t)
	src, err := s.DeskTokens("mallory")
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := src.Token(); err == nil {
		t.Errorf("mallory got %q", tok)
	}
}
