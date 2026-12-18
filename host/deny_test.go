package host

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
)

func toolNamesOf(t *testing.T, app *App) []string {
	t.Helper()
	tools, err := app.sources.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(tools))
	for i, d := range tools {
		names[i] = d.Name
	}
	return names
}

func TestAppDenyListHidesTools(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Deny = []string{"echo"}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	names := toolNamesOf(t, app)
	if slices.Contains(names, "echo") || len(names) == 0 {
		t.Fatalf("tools = %v, want every tool but echo", names)
	}
}

func TestAllowAndDenyListsFailValidation(t *testing.T) {
	cases := map[string]ServerConfig{
		"both":                     {ID: "s", URL: "http://x/mcp", Allow: []string{"a"}, Deny: []string{"b"}},
		"empty allow":              {ID: "s", URL: "http://x/mcp", Allow: []string{}},
		"empty deny":               {ID: "s", URL: "http://x/mcp", Deny: []string{}},
		"star and a name in allow": {ID: "s", URL: "http://x/mcp", Allow: []string{"*", "echo"}},
		"star in deny":             {ID: "s", URL: "http://x/mcp", Deny: []string{"*"}},
		"star allow and a deny":    {ID: "s", URL: "http://x/mcp", Allow: []string{"*"}, Deny: []string{"echo"}},
	}
	for name, sc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}, Servers: []ServerConfig{sc}}
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate passed")
			}
		})
	}
	ok := &Config{Model: ModelConfig{BaseURL: "http://unused", Model: "stub"}, Servers: []ServerConfig{{ID: "s", URL: "http://x/mcp", Deny: []string{"b"}}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a deny list alone failed Validate: %v", err)
	}
}

// A config file decodes "allow": [] to an empty list, which Validate
// refuses, and leaves a missing field nil, which it accepts.
func TestEmptyAllowInAConfigFileFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agentchat.json")
	if err := os.WriteFile(path, []byte(`{"model":{"baseUrl":"http://unused","model":"stub"},"servers":[{"id":"s","url":"http://x/mcp","allow":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(path)
	if err == nil || !strings.Contains(err.Error(), "allow is empty") || !strings.Contains(err.Error(), `["*"]`) {
		t.Fatalf(`err = %v, want "allow is empty" pointing at ["*"]`, err)
	}
}

func TestAllowStarOffersEveryTool(t *testing.T) {
	ts := startTestServer(t)
	plain := testConfig(ts.URL)
	app, err := NewApp(plain, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	all := toolNamesOf(t, app)
	app.Close()

	star := testConfig(ts.URL)
	star.Servers[0].Allow = []string{"*"}
	if err := star.Validate(); err != nil {
		t.Fatalf(`allow ["*"] failed Validate: %v`, err)
	}
	app, err = NewApp(star, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	got := toolNamesOf(t, app)
	slices.Sort(all)
	slices.Sort(got)
	if len(all) == 0 || !slices.Equal(got, all) {
		t.Fatalf(`allow ["*"] offered %v, want every tool %v`, got, all)
	}
}
