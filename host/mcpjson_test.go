package host

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
)

func TestServersFromMCPJSONMapsEveryField(t *testing.T) {
	got, err := ServersFromMCPJSON([]byte(`{"mcpServers": {
	  "github": {"type": "stdio", "command": "npx", "args": ["-y", "server-github"],
	             "env": {"GITHUB_TOKEN": "${GITHUB_TOKEN}"}, "description": "Issues and PRs",
	             "excludedTools": ["delete_repo"], "disabled": false},
	  "docs": {"type": "streamable-http", "url": "https://example.com/mcp",
	           "headers": {"X-Api-Key": "${DOCS_KEY}"}, "allowedTools": ["search"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []ServerConfig{
		{ID: "docs", URL: "https://example.com/mcp", Headers: map[string]string{"X-Api-Key": "${DOCS_KEY}"}, Allow: []string{"search"}},
		{ID: "github", Description: "Issues and PRs", Command: "npx", Args: []string{"-y", "server-github"},
			Env: map[string]string{"GITHUB_TOKEN": "${GITHUB_TOKEN}"}, Deny: []string{"delete_repo"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	cfg := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}, Servers: got}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the loaded servers fail Validate: %v", err)
	}
}

func TestServersFromMCPJSONRefusesABadShape(t *testing.T) {
	for _, tc := range []struct{ entry, want string }{
		{`{}`, "set command or url"},
		{`{"command": "x", "url": "http://h"}`, "not both"},
		{`{"type": "stdio", "url": "http://h"}`, `type "stdio" needs command`},
		{`{"type": "http", "command": "x"}`, `type "http" needs url`},
		{`{"type": "sse", "url": "http://h"}`, `"sse" is not supported`},
		{`{"type": "ws", "url": "http://h"}`, `type "ws"`},
		{`{"command": "x", "headers": {"A": "b"}}`, "headers apply to a url server"},
		{`{"url": "http://h", "args": ["a"]}`, "args and env apply to a command server"},
		{`{"url": "http://h", "env": {"A": "b"}}`, "args and env apply to a command server"},
		{`{"command": "x", "allowedTools": ["a"], "excludedTools": ["b"]}`, "not both"},
		{`{"command": "x", "allowedTools": []}`, "allowedTools is empty"},
		{`{"command": "x", "excludedTools": []}`, "excludedTools is empty"},
		{`{"command": 3}`, "cannot unmarshal"},
	} {
		_, err := ServersFromMCPJSON([]byte(`{"mcpServers": {"bad": ` + tc.entry + `}}`))
		if err == nil || !strings.Contains(err.Error(), `server "bad"`) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming the server and saying %q", tc.entry, err, tc.want)
		}
	}
}

func TestServersFromMCPJSONNeedsTheServersObject(t *testing.T) {
	for _, doc := range []string{`{}`, `{"servers": {}}`, `not json`} {
		if _, err := ServersFromMCPJSON([]byte(doc)); err == nil {
			t.Errorf("%s: no error", doc)
		}
	}
	got, err := ServersFromMCPJSON([]byte(`{"mcpServers": {}}`))
	if err != nil || len(got) != 0 {
		t.Errorf("an empty mcpServers = %v, %v; want no servers and no error", got, err)
	}
}

func TestAStdioServerFromMCPJSONStartsWithItsEnv(t *testing.T) {
	t.Setenv("CHAKRA_TEST_MY_TOKEN", "tok")
	doc, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"demo": map[string]any{"command": stdioServer(t), "env": map[string]string{"TOKEN": "${CHAKRA_TEST_MY_TOKEN}"}},
	}})
	servers, err := ServersFromMCPJSON(doc)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}, Servers: servers}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if got, err := callText(t, app, "getenv", map[string]any{"name": "TOKEN"}); err != nil || got != "tok" {
		t.Fatalf("TOKEN = %q (err %v), want tok", got, err)
	}
}
