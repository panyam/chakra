package host

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
	"github.com/panyam/oneauth/outbound/entra"
	"github.com/panyam/oneauth/outbound/entra/entratest"
)

// entraGateway answers the gateway's OpenAI route with "hi", and only for a
// bearer token the fake Entra issued.
func entraGateway(t *testing.T, idp *entratest.Server) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !idp.ValidToken(tok) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func askGateway(t *testing.T, conn connection.Config, opts ...entra.Option) {
	t.Helper()
	reg, err := newConnectionRegistry(&ConnectionsConfig{Active: "dbx", Connections: map[string]ConnectionConfig{"dbx": conn}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reg.entraOpts = opts
	p, err := reg.ActiveProvider()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "hi" {
		t.Fatalf("answer %q", resp.Text)
	}
}

func gatewayConn(base string, e *connection.EntraConfig) connection.Config {
	return connection.Config{Type: connection.TypeDatabricks, API: "openai", BaseURL: base, Model: "system.ai.m", Entra: e}
}

func TestEntraClientSecretReachesTheGateway(t *testing.T) {
	idp := entratest.New(t)
	idp.AddSecretApp("tenant-1", "app-1", "s3cret")
	t.Setenv("DBX_CLIENT_ID", "app-1")
	t.Setenv("DBX_SECRET", "s3cret")
	askGateway(t, gatewayConn(entraGateway(t, idp), &connection.EntraConfig{
		Kind: "client-secret", Tenant: "tenant-1", Authority: idp.URL,
		ClientIDEnv: "DBX_CLIENT_ID", ClientSecretEnv: "DBX_SECRET",
	}))
}

// A pod with workload identity sets only the kind. The tenant, client id
// and token file come from the variables Azure's webhook sets.
func TestEntraWorkloadIdentityUsesAzureDefaults(t *testing.T) {
	idp := entratest.New(t)
	idp.AddFederatedApp("tenant-1", "app-1", "system:serviceaccount:ns:agent")
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(idp.FederatedToken("system:serviceaccount:ns:agent", time.Now().Add(time.Hour))), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_TENANT_ID", "tenant-1")
	t.Setenv("AZURE_CLIENT_ID", "app-1")
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", file)
	e := &connection.EntraConfig{Kind: "workload-identity", Authority: idp.URL}
	askGateway(t, gatewayConn(entraGateway(t, idp), e))
}

func TestEntraManagedIdentityEndpointComesFromTheHost(t *testing.T) {
	idp := entratest.New(t)
	idp.AddManagedIdentity("")
	askGateway(t, gatewayConn(entraGateway(t, idp), &connection.EntraConfig{Kind: "managed-identity"}),
		entra.WithManagedIdentityURL(idp.ManagedIdentityURL()))
}

func TestEntraConfigErrors(t *testing.T) {
	cases := map[string]connection.Config{
		"unknown kind":  gatewayConn("https://w", &connection.EntraConfig{Kind: "password"}),
		"no token file": gatewayConn("https://w", &connection.EntraConfig{Kind: "workload-identity", TokenFileEnv: "DBX_UNSET_FILE"}),
		"missing cert":  gatewayConn("https://w", &connection.EntraConfig{Kind: "certificate", CertificateFile: "/nope", CertificateKeyFile: "/nope"}),
	}
	for name, c := range cases {
		if _, err := withEntraTokens(c); err == nil || !strings.Contains(err.Error(), "entra:") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// A server with one App per chat session builds the provider once and shares
// it, so the sessions sign in to Entra once between them (#597).
func TestSharedProviderFetchesOneEntraToken(t *testing.T) {
	idp := entratest.New(t)
	idp.AddSecretApp("tenant-1", "app-1", "s3cret")
	t.Setenv("DBX_CLIENT_ID", "app-1")
	t.Setenv("DBX_SECRET", "s3cret")
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !idp.ValidToken(tok) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls.Add(1)
		_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}` + "\n\n"))
	}))
	t.Cleanup(gw.Close)

	p, err := DefaultProviderBuilder(gatewayConn(gw.URL, &connection.EntraConfig{
		Kind: "client-secret", Tenant: "tenant-1", Authority: idp.URL,
		ClientIDEnv: "DBX_CLIENT_ID", ClientSecretEnv: "DBX_SECRET",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		cfg := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}}
		app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(p))
		if err != nil {
			t.Fatal(err)
		}
		if err := app.RunTurn(context.Background(), "hello"); err != nil {
			t.Fatal(err)
		}
		app.Close()
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("gateway answered %d calls, want 2", n)
	}
	if n := len(idp.Requests()); n != 1 {
		t.Errorf("Entra got %d token requests, want 1", n)
	}
}
