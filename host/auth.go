package host

import (
	"fmt"
	"os"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
	extauth "github.com/panyam/mcpkit/ext/auth"
)

// authOption maps a server's AuthConfig onto a client option. The option is a
// static bearer header, a discovery-driven client-credentials token source,
// or an interactive authorization-code (oauth) token source. mcpkit's
// ext/auth handles PRM to AS resolution, PKCE, caching, and refresh. Nil
// config means unauthenticated. For the oauth type it also returns the token
// source as a loginSource, so the host can force a fresh login later. The
// other types return a nil loginSource. Config validation has already checked
// env presence, so this only assembles.
func authOption(sc ServerConfig, opener func(string) error) (client.ClientOption, loginSource, error) {
	if sc.Auth == nil {
		return nil, nil, nil
	}
	switch sc.Auth.Type {
	case "bearer":
		return client.WithClientBearerToken(os.Getenv(sc.Auth.TokenEnv)), nil, nil
	case "client-credentials":
		return client.WithTokenSource(clientCredentialsSource(sc)), nil, nil
	case "oauth":
		src := oauthSource(sc, opener)
		return client.WithTokenSource(src), src, nil
	default:
		return nil, nil, fmt.Errorf("agentchat: server %s: unsupported auth type %q", sc.ID, sc.Auth.Type)
	}
}

// WithServerTokens gives this App's connection to a server its own bearer
// token. tokens runs once per configured server while NewApp builds the
// connections. A nil source leaves that server to its AuthConfig, and a
// non-nil one replaces the AuthConfig for this App.
//
// An App per signed-in user needs this. Say alice and bob each have a web
// session, and the agent acts in an app's MCP server for each of them. With
// a token for alice on alice's App and one for bob on bob's, the server
// reads each caller's subject from the token's claims. AuthConfig reads one token from
// the environment, so every App would send the same one. The token's audience
// should be the server it goes to. Don't forward the user's own token, since
// MCP forbids token passthrough: mint one for the server, or exchange the
// user's token for one (RFC 8693).
//
// The client calls Token before each request, so a source can refresh an
// expired token. A 401 from the server leaves the server not ready, as with
// any other auth type.
func WithServerTokens(tokens func(serverID string) core.TokenSource) AppOption {
	return func(o *appOptions) { o.serverTokens = tokens }
}

// serverToken is the WithServerTokens source for server id, or nil.
func (o *appOptions) serverToken(id string) core.TokenSource {
	if o.serverTokens == nil {
		return nil
	}
	return o.serverTokens(id)
}

// oauthSource builds the interactive authorization-code token source. It
// self-registers via DCR when no client is pre-registered, and otherwise pins
// the client from clientIdEnv (+ optional clientSecretEnv). Scopes are empty
// by default, so acquisition follows the server's 401 WWW-Authenticate
// challenge. opener overrides how the authorization URL is opened, and nil
// uses the platform default browser. WithBrowserOpener injects a custom
// opener, such as a headless launcher or, in tests, a scripted
// redirect-follower.
func oauthSource(sc ServerConfig, opener func(string) error) *extauth.OAuthTokenSource {
	s := &extauth.OAuthTokenSource{
		ServerURL:     sc.URL,
		Scopes:        sc.Auth.Scopes,
		AllowInsecure: sc.Auth.AllowInsecure,
		OpenBrowser:   opener,
	}
	if sc.Auth.ClientIDEnv != "" {
		s.ClientID = os.Getenv(sc.Auth.ClientIDEnv)
		s.ClientSecret = os.Getenv(sc.Auth.ClientSecretEnv)
	} else {
		s.EnableDCR = true
	}
	return s
}

func clientCredentialsSource(sc ServerConfig) *extauth.ClientCredentialsTokenSource {
	return &extauth.ClientCredentialsTokenSource{
		ServerURL:     sc.URL,
		ClientID:      os.Getenv(sc.Auth.ClientIDEnv),
		ClientSecret:  os.Getenv(sc.Auth.ClientSecretEnv),
		Scopes:        sc.Auth.Scopes,
		AllowInsecure: sc.Auth.AllowInsecure,
	}
}
