package connection

// EntraConfig asks for Microsoft Entra ID tokens on a connection, in place of
// a static key (#546). It is data only. The root module can't sign in to
// Entra without a new dependency (CONSTRAINTS A10), so the host builds the
// token source with oneauth and sets Config.Tokens. Build on its own refuses
// a connection with Entra and no Tokens.
//
// Each field that names a secret names an environment variable or a file,
// never the secret itself. Empty fields fall back to the variables Azure's
// own SDKs read, so a pod with workload identity needs only
// {"kind": "workload-identity"}.
type EntraConfig struct {
	// Kind is how the app proves who it is: "client-secret",
	// "certificate", "workload-identity" or "managed-identity".
	Kind string `json:"kind"`

	// Tenant is the directory's tenant id or domain. Empty reads
	// AZURE_TENANT_ID. A managed identity takes none.
	Tenant string `json:"tenant,omitempty"`

	// ClientIDEnv names the variable holding the app's client id. Empty
	// reads AZURE_CLIENT_ID. For a managed identity, an empty client id
	// picks the system-assigned identity.
	ClientIDEnv string `json:"clientIdEnv,omitempty"`

	// ClientSecretEnv names the variable holding the client secret, for
	// "client-secret". Empty reads AZURE_CLIENT_SECRET.
	ClientSecretEnv string `json:"clientSecretEnv,omitempty"`

	// CertificateFile and CertificateKeyFile are PEM files, for
	// "certificate".
	CertificateFile    string `json:"certificateFile,omitempty"`
	CertificateKeyFile string `json:"certificateKeyFile,omitempty"`

	// TokenFileEnv names the variable holding the path of the federated
	// token file, for "workload-identity". Empty reads
	// AZURE_FEDERATED_TOKEN_FILE. The file is read again on each refresh,
	// since Kubernetes rotates it.
	TokenFileEnv string `json:"tokenFileEnv,omitempty"`

	// Resource is what the token is for. Empty means Azure Databricks
	// (2ff814a6-3304-4ab8-85cb-cd0e6f879c1d) on a
	// databricks-unity-ai-gateway connection, and is an error elsewhere.
	Resource string `json:"resource,omitempty"`

	// Authority overrides https://login.microsoftonline.com, for a national
	// cloud. A managed identity ignores it.
	Authority string `json:"authority,omitempty"`
}
