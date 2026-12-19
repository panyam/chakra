package host

import (
	"fmt"
	"os"

	"github.com/panyam/chakra/connection"
	"github.com/panyam/oneauth/outbound"
	"github.com/panyam/oneauth/outbound/entra"
)

// entraTokens is the connection.TokenSource the host builds from a
// connection's entra block (#546). oneauth's outbound/entra fetches and
// caches the token, and Invalidate lets connection.BearerClient drop it after
// a 401.
type entraTokens struct {
	src *entra.Source
}

func (e entraTokens) Token() (string, error) {
	return outbound.AccessTokenSource{Source: e.src}.Token()
}

func (e entraTokens) Invalidate() { e.src.Invalidate() }

// withEntraTokens sets conn.Tokens from conn.Entra, and returns conn
// unchanged when it has no entra block or already has Tokens. opts reach entra.New, and a test
// passes the fake's managed identity URL through them.
//
// The managed identity endpoint comes only from the host's environment
// (IDENTITY_ENDPOINT and IDENTITY_HEADER on App Service and Container Apps),
// never from the config. A config could otherwise send the host's identity
// token to any URL.
func withEntraTokens(conn connection.Config, opts ...entra.Option) (connection.Config, error) {
	e := conn.Entra
	if e == nil || conn.Tokens != nil {
		return conn, nil
	}
	cfg := entra.Config{
		Authority: e.Authority,
		ClientID:  envOr(e.ClientIDEnv, "AZURE_CLIENT_ID"),
		Resource:  e.Resource,
	}
	if cfg.Resource == "" {
		if conn.Type != connection.TypeDatabricks {
			return conn, fmt.Errorf("entra: set resource, the API the token is for")
		}
		cfg.Resource = entra.DatabricksResource
	}
	if e.Kind != "managed-identity" {
		cfg.TenantID = e.Tenant
		if cfg.TenantID == "" {
			cfg.TenantID = os.Getenv("AZURE_TENANT_ID")
		}
	}
	switch e.Kind {
	case "client-secret":
		cfg.Kind = entra.ClientSecret
		cfg.ClientSecret = envOr(e.ClientSecretEnv, "AZURE_CLIENT_SECRET")
	case "certificate":
		cfg.Kind = entra.Certificate
		key, err := os.ReadFile(e.CertificateKeyFile)
		if err != nil {
			return conn, fmt.Errorf("entra: certificateKeyFile: %w", err)
		}
		cert, err := os.ReadFile(e.CertificateFile)
		if err != nil {
			return conn, fmt.Errorf("entra: certificateFile: %w", err)
		}
		cfg.CertificateKeyPEM, cfg.CertificatePEM = key, cert
	case "workload-identity":
		cfg.Kind = entra.WorkloadIdentity
		path := envOr(e.TokenFileEnv, "AZURE_FEDERATED_TOKEN_FILE")
		if path == "" {
			return conn, fmt.Errorf("entra: workload-identity needs the federated token file's path in %s", envName(e.TokenFileEnv, "AZURE_FEDERATED_TOKEN_FILE"))
		}
		ref, err := outbound.ParseSecretRef("file:" + path)
		if err != nil {
			return conn, fmt.Errorf("entra: federated token file: %w", err)
		}
		cfg.FederatedToken = ref
	case "managed-identity":
		cfg.Kind = entra.ManagedIdentity
		cfg.Authority = ""
		if ep := os.Getenv("IDENTITY_ENDPOINT"); ep != "" {
			opts = append([]entra.Option{entra.WithIdentityEndpoint(ep, os.Getenv("IDENTITY_HEADER"))}, opts...)
		}
	default:
		return conn, fmt.Errorf("entra: kind must be client-secret, certificate, workload-identity or managed-identity, not %q", e.Kind)
	}
	src, err := entra.New(cfg, opts...)
	if err != nil {
		return conn, fmt.Errorf("entra: %w", err)
	}
	conn.Tokens = entraTokens{src: src}
	return conn, nil
}

// envOr reads the variable name, or fallback when name is empty.
func envOr(name, fallback string) string {
	return os.Getenv(envName(name, fallback))
}

func envName(name, fallback string) string {
	if name == "" {
		return fallback
	}
	return name
}
