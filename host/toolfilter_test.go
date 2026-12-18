package host

import (
	"context"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func listWarnings(t *testing.T, allow, deny []string) string {
	t.Helper()
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.Servers[0].Allow, cfg.Servers[0].Deny = allow, deny
	warn := &warnings{}
	app, err := NewApp(cfg, &strings.Builder{}, strings.NewReader(""), WithProvider(chakratest.NewStubProvider()), WithObserver(warn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	toolNamesOf(t, app)
	toolNamesOf(t, app)
	return warn.all()
}

func TestAllowListWarnsAboutAToolTheServerLacks(t *testing.T) {
	got := listWarnings(t, []string{"echo", "ecoh"}, nil)
	if strings.Count(got, "ecoh") != 1 || !strings.Contains(got, "allow") || strings.Contains(got, "echo,") {
		t.Fatalf("warnings = %q, want one allow warning naming only ecoh", got)
	}
}

func TestDenyListWarnsAboutAToolTheServerLacks(t *testing.T) {
	got := listWarnings(t, nil, []string{"nosuch"})
	if !strings.Contains(got, "deny lists nosuch") {
		t.Fatalf("warnings = %q, want a deny warning naming nosuch", got)
	}
}

func TestAllowStarGetsNoUnknownNameWarning(t *testing.T) {
	if got := listWarnings(t, []string{"*"}, nil); strings.Contains(got, "doesn't offer") {
		t.Fatalf(`allow ["*"] warned: %q`, got)
	}
}

// The host caches a server's listing, so a reconnect or a cache flush is
// what lists again. The warning still comes once.
func TestListCheckWarnsOnlyOnTheFirstListing(t *testing.T) {
	src := agent.NewFuncSource()
	if err := agent.AddFunc(src, "echo", "echoes", func(context.Context, struct{}) (string, error) { return "", nil }); err != nil {
		t.Fatal(err)
	}
	var warned []string
	check := newListCheck(src, ServerConfig{ID: "s", Allow: []string{"echo", "ecoh"}}, func(m string) { warned = append(warned, m) })
	for range 2 {
		if _, err := check.Tools(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(warned) != 1 || warned[0] != "server s: allow lists ecoh, which the server doesn't offer" {
		t.Fatalf("warned = %q, want one warning about ecoh", warned)
	}
}
