package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// #546: a Databricks Unity AI Gateway connection, with Entra ID tokens. The
// cases run agentchat on such a connection against a fake gateway and a fake
// Entra.

const (
	q546Entries = "A connection entry with `api: openai` and one with `api: anthropic` each run a turn against a fake gateway that checks the bearer token."
	q546API     = "An `api` field picks the wire the gateway exposes for that model: `openai`, `anthropic` or `gemini`, each mapped to the existing provider for that wire."
	q546Source  = "Entra client credentials and workload identity are the two cases that matter."
	q546Early   = "Tokens refresh before they expire"
	q546Once    = "a 401 triggers one refresh and retry."
	q546Expired = "An expired token is refreshed without failing the turn."
)

const (
	assumeKey   = "the connection's apiKeyEnv can hold the gateway's bearer token, as it does for every other connection type"
	assumeEntra = `the connection takes an "entra" block with "kind" ("client-secret" or "workload-identity"), "tenant" and "authority" (Entra's base URL), and reads AZURE_CLIENT_ID, AZURE_CLIENT_SECRET and AZURE_FEDERATED_TOKEN_FILE`
)

const answer546 = "the gateway says hello"

// gateway is a fake Databricks gateway and the Entra that gives out its
// tokens. The gateway takes a token until it expires or is revoked.
type gateway struct {
	*httptest.Server

	Fixed  string        // a token that is always good
	Life   time.Duration // how long an Entra token is good for
	Slow   time.Duration // how long the first model reply takes
	Revoke int           // how many tokens stop working after one use
	Script []SpecReply   // the model's replies, or just answer546

	mu      sync.Mutex
	issued  map[string]time.Time // each token's expiry
	used    map[string]int
	forms   []map[string]string // each Entra token request
	wires   []string            // the wire of each answered request
	refused []string            // each 401: why
}

func newGateway(l *Lab, g *gateway) *gateway {
	g.issued, g.used = map[string]time.Time{}, map[string]int{}
	if g.Life == 0 {
		g.Life = time.Hour
	}
	if len(g.Script) == 0 {
		g.Script = []SpecReply{Text(answer546)}
	}
	g.Server = httptest.NewServer(g)
	l.stop = append(l.stop, g.Close)
	return g
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token") {
		g.token(w, r)
		return
	}
	wire := ""
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/chat/completions"):
		wire = "openai"
	case strings.HasSuffix(p, "/v1/messages"):
		wire = "anthropic"
	case strings.Contains(p, "enerateContent"):
		wire = "gemini"
	default:
		http.NotFound(w, r)
		return
	}
	var body struct {
		Stream bool `json:"stream"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	g.mu.Lock()
	expiry, known := g.issued[tok]
	why := ""
	switch {
	case g.Fixed != "" && tok == g.Fixed:
	case !known:
		why = "unknown token"
	case time.Now().After(expiry):
		why = "expired token"
	case len(g.issued) <= g.Revoke && g.used[tok] > 0 || g.Revoke < 0:
		why = "revoked token"
	}
	if why != "" {
		g.refused = append(g.refused, why)
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error": {"message": %q}}`, why)
		return
	}
	g.used[tok]++
	n := len(g.wires)
	g.wires = append(g.wires, wire)
	g.mu.Unlock()
	if n == 0 {
		time.Sleep(g.Slow)
	}
	rep := g.Script[min(n, len(g.Script)-1)]
	var calls []sseCall
	for i, c := range rep.Calls {
		calls = append(calls, sseCall{id: fmt.Sprintf("call_%d_%d", n, i), name: c.Tool, args: c.Args})
	}
	switch wire {
	case "openai":
		writeSSE(w, calls, rep.Text)
	case "anthropic":
		writeMessages(w, body.Stream, rep.Text)
	case "gemini":
		writeGemini(w, strings.Contains(r.URL.Path, ":stream"), rep.Text)
	}
}

// token is Entra's v2 token endpoint.
func (g *gateway) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	form := map[string]string{"path": r.URL.Path}
	for k := range r.PostForm {
		form[k] = r.PostForm.Get(k)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.forms = append(g.forms, form)
	tok := fmt.Sprintf("entra-%d", len(g.forms))
	g.issued[tok] = time.Now().Add(g.Life)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"access_token": %q, "token_type": "Bearer", "expires_in": %d}`, tok, int(g.Life.Seconds()))
}

// writeMessages answers on Anthropic's Messages wire.
func writeMessages(w http.ResponseWriter, stream bool, text string) {
	quoted, _ := json.Marshal(text)
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id": "m", "type": "message", "role": "assistant", "content": [{"type": "text", "text": %s}], "stop_reason": "end_turn", "usage": {"input_tokens": 1, "output_tokens": 1}}`, quoted)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range [][2]string{
		{"message_start", `"message": {"id": "m", "type": "message", "role": "assistant", "content": [], "usage": {"input_tokens": 1, "output_tokens": 0}}`},
		{"content_block_start", `"index": 0, "content_block": {"type": "text", "text": ""}`},
		{"content_block_delta", fmt.Sprintf(`"index": 0, "delta": {"type": "text_delta", "text": %s}`, quoted)},
		{"content_block_stop", `"index": 0`},
		{"message_delta", `"delta": {"stop_reason": "end_turn"}, "usage": {"output_tokens": 1}`},
		{"message_stop", `"x": 0`},
	} {
		fmt.Fprintf(w, "event: %s\ndata: {\"type\": %q, %s}\n\n", e[0], e[0], e[1])
	}
}

// writeGemini answers on Gemini's generateContent wire.
func writeGemini(w http.ResponseWriter, stream bool, text string) {
	b, _ := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": text}}},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 1, "candidatesTokenCount": 1, "totalTokenCount": 2},
	})
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", b)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

// exec runs agentchat on a gateway connection with api. auth is the rest of
// the entry's JSON.
func (g *gateway) exec(l *Lab, api, auth string, env ...string) (Run, error) {
	return l.Exec(input{
		Config: fmt.Sprintf(`{"connections": {"active": "gw", "connections": {"gw": {
			"type": "databricks-unity-ai-gateway", "api": %q, "baseUrl": %q, "model": "m", "maxTokens": 1000, %s
		}}}}`, api, g.URL, auth),
		Env: env,
	})
}

// answered fails unless the run ended with answer546, and every request came
// on wire.
func (g *gateway) answered(r Run, err error, wire string) error {
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Exit != 0 || !strings.Contains(r.Stdout, answer546) {
		if len(g.wires)+len(g.refused) == 0 {
			return fmt.Errorf("agentchat sent the gateway nothing: %s", lastLine(r.Output()))
		}
		return fmt.Errorf("the turn exits %d with no answer. The gateway answered %d requests and refused %q", r.Exit, len(g.wires), g.refused)
	}
	if i := slices.IndexFunc(g.wires, func(w string) bool { return w != wire }); i >= 0 {
		return fmt.Errorf("a request came on the %s wire, want %s", g.wires[i], wire)
	}
	return nil
}

const keyAuth = `"apiKeyEnv": "SPEC_GATEWAY_TOKEN"`

// keyTurn runs one turn on api with the token in a variable.
func keyTurn(api string) func(*Lab) error {
	return func(l *Lab) error {
		g := newGateway(l, &gateway{Fixed: "fixed-token"})
		r, err := g.exec(l, api, keyAuth, "SPEC_GATEWAY_TOKEN=fixed-token")
		return g.answered(r, err, api)
	}
}

// secretTurn runs a turn on the openai wire with Entra client credentials.
func (g *gateway) secretTurn(l *Lab) (Run, error) {
	return g.exec(l, "openai", fmt.Sprintf(`"entra": {"kind": "client-secret", "tenant": "spec-tenant", "authority": %q}`, g.URL),
		"AZURE_CLIENT_ID=spec-client", "AZURE_CLIENT_SECRET=spec-secret")
}

// twoSteps makes the turn need two model calls.
var twoSteps = []SpecReply{Call("echo", echoHi), Text(answer546)}

var spec546 = Spec{
	Issue: 546,
	Cases: []Case{
		{
			// Base sends an unknown type with a baseUrl over the OpenAI
			// wire, so this passes there.
			ID:      "openai-turn",
			Source:  Guard("an entry with this type, api openai and a token in apiKeyEnv already runs, as any unknown type does"),
			Assumes: assumeKey,
			Do:      keyTurn("openai"),
		},
		{ID: "anthropic-turn", Source: Issue(q546Entries), Assumes: assumeKey, Do: keyTurn("anthropic")},
		{ID: "gemini-turn", Source: Issue(q546API), Assumes: assumeKey, Do: keyTurn("gemini")},
		{
			ID:      "unknown-api-refused",
			Source:  Issue(q546API),
			Assumes: assumeKey,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{Fixed: "fixed-token"})
				r, _ := g.exec(l, "cohere", keyAuth, "SPEC_GATEWAY_TOKEN=fixed-token")
				if len(g.wires) > 0 {
					return fmt.Errorf("api cohere runs a turn on the %s wire", g.wires[0])
				}
				if out := r.Output(); !strings.Contains(out, "anthropic") || !strings.Contains(out, "gemini") {
					return fmt.Errorf("the error for api cohere doesn't list the wires: %s", lastLine(out))
				}
				return nil
			},
		},
		{
			ID:      "entra-client-secret",
			Source:  Issue(q546Source),
			Assumes: assumeEntra,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{})
				r, err := g.secretTurn(l)
				if err := g.answered(r, err, "openai"); err != nil {
					return err
				}
				f := g.forms[0]
				if f["grant_type"] != "client_credentials" || f["client_id"] != "spec-client" || f["client_secret"] != "spec-secret" || !strings.Contains(f["path"], "/spec-tenant/") {
					return fmt.Errorf("Entra got %v", f)
				}
				return nil
			},
		},
		{
			ID:      "entra-workload-identity",
			Source:  Issue(q546Source),
			Assumes: assumeEntra,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{})
				file := l.Dir + "/federated"
				if err := os.WriteFile(file, []byte("cluster-token\n"), 0o600); err != nil {
					return err
				}
				r, err := g.exec(l, "openai", fmt.Sprintf(`"entra": {"kind": "workload-identity", "tenant": "spec-tenant", "authority": %q}`, g.URL),
					"AZURE_CLIENT_ID=spec-client", "AZURE_FEDERATED_TOKEN_FILE="+file)
				if err := g.answered(r, err, "openai"); err != nil {
					return err
				}
				if f := g.forms[0]; f["client_assertion"] != "cluster-token" {
					return fmt.Errorf("Entra got %v, want the cluster's token as client_assertion", f)
				}
				return nil
			},
		},
		{
			// The first token expires while the model answers. The next
			// request has to carry a new one.
			ID:      "refresh-before-expiry",
			Source:  Issue(q546Early),
			Assumes: assumeEntra,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{Life: 2 * time.Second, Slow: 2100 * time.Millisecond, Script: twoSteps})
				r, err := g.secretTurn(l)
				if err := g.answered(r, err, "openai"); err != nil {
					return err
				}
				if len(g.refused) > 0 {
					return fmt.Errorf("the gateway refused %q", g.refused)
				}
				return nil
			},
		},
		{
			// Entra said the token had an hour left, and the gateway
			// already refuses it.
			ID:      "refused-token-is-refreshed",
			Source:  Issue(q546Expired),
			Assumes: assumeEntra,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{Revoke: 1, Script: twoSteps})
				r, err := g.secretTurn(l)
				if err := g.answered(r, err, "openai"); err != nil {
					return err
				}
				if len(g.refused) != 1 || len(g.forms) != 2 {
					return fmt.Errorf("the gateway refused %q and Entra gave %d tokens, want one refusal and two tokens", g.refused, len(g.forms))
				}
				return nil
			},
		},
		{
			ID:      "one-retry-after-401",
			Source:  Issue(q546Once),
			Assumes: assumeEntra,
			Do: func(l *Lab) error {
				g := newGateway(l, &gateway{Revoke: -1})
				r, _ := g.secretTurn(l)
				if r.Exit == 0 {
					return fmt.Errorf("the turn passes, and the gateway refused every request")
				}
				if len(g.refused) != 2 || len(g.forms) != 2 {
					return fmt.Errorf("the gateway refused %d requests and Entra gave %d tokens, want 2 and 2", len(g.refused), len(g.forms))
				}
				return nil
			},
		},
	},
}
