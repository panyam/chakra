package host

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func stubCall(id, name, args string) chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Args: core.NewRawJSON([]byte(args))}}}
}

// orderTools is a source with a refund tool, a pinned tool and decoys.
func orderTools(t *testing.T) *agent.FuncSource {
	t.Helper()
	src := agent.NewFuncSource()
	type none struct{}
	names := []string{"orders_get", "orders_refund"}
	for i := range 10 {
		names = append(names, fmt.Sprintf("decoy_%d", i))
	}
	for _, name := range names {
		if err := agent.AddFunc(src, name, "does "+name, func(context.Context, none) (string, error) { return "ok", nil }); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func offeredNames(req agent.ProviderRequest) []string {
	var out []string
	for _, d := range req.Tools {
		out = append(out, d.Name)
	}
	return out
}

func TestToolSearchInTheHost(t *testing.T) {
	ts := startTestServer(t)
	cfg := testConfig(ts.URL)
	cfg.ToolSearch = &ToolSearchConfig{Pinned: []string{"orders_g*"}}
	cfg.Memory = &MemoryConfig{}
	cfg.Offload = &OffloadConfig{}
	stub := chakratest.NewStubProvider(
		stubCall("c1", agent.SearchToolsName, `{"query":"refund"}`),
		stubCall("c2", "orders_refund", `{}`),
		chakratest.StubTurn{Text: "done"},
	)
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithToolSource("orders", orderTools(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "refund it"); err != nil {
		t.Fatal(err)
	}
	reqs := stub.Requests()
	first := offeredNames(reqs[0])
	for _, want := range []string{"orders_get", agent.SearchToolsName, agent.ReadToolResultName, "remember", "recall"} {
		if !slices.Contains(first, want) {
			t.Errorf("the first call offered %v, want %s in it", first, want)
		}
	}
	if slices.ContainsFunc(first, func(n string) bool { return n == "orders_refund" || n == "echo" || strings.HasPrefix(n, "decoy_") }) {
		t.Errorf("the first call offered %v, want no unpinned server or source tool", first)
	}
	if got, want := offeredNames(reqs[1]), append(slices.Clone(first), "orders_refund"); !slices.Equal(got, want) {
		t.Errorf("after the search the model was offered %v, want %v", got, want)
	}
	last := reqs[2].Messages[len(reqs[2].Messages)-1]
	if last.Text != "ok" {
		t.Errorf("the refund returned %q, want ok", last.Text)
	}
}

// A search taints nothing, so a policy about outside content doesn't start
// asking because the model looked for a tool.
func TestToolSearchIsNotOutsideContent(t *testing.T) {
	var facts []agent.SessionFacts
	policy := PolicyConfig{Decider: agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
		facts = append(facts, req.Session)
		return agent.PolicyDecision{Allow: true}, nil
	})}
	cfg := testConfig(startTestServer(t).URL)
	cfg.ToolSearch = &ToolSearchConfig{}
	stub := chakratest.NewStubProvider(
		stubCall("c1", agent.SearchToolsName, `{"query":"refund"}`),
		stubCall("c2", "orders_refund", `{}`),
		chakratest.StubTurn{Text: "done"},
	)
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(stub), WithToolSource("orders", orderTools(t)), WithPolicy(policy))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "refund it"); err != nil {
		t.Fatal(err)
	}
	if len(facts) != 2 || facts[1].SawUntrusted() {
		t.Errorf("session facts per call = %v, want two with nothing untrusted", facts)
	}
}

func TestToolSearchConfigIsChecked(t *testing.T) {
	for want, mutate := range map[string]func(*Config){
		"limit": func(c *Config) { c.ToolSearch = &ToolSearchConfig{Limit: -1} },
		"empty": func(c *Config) { c.ToolSearch = &ToolSearchConfig{Pinned: []string{""}} },
		"team":  func(c *Config) { c.ToolSearch, c.Team = &ToolSearchConfig{}, &HostTeamConfig{} },
	} {
		cfg := testConfig("http://127.0.0.1:1")
		mutate(cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate() = %v, want %q in it", err, want)
		}
		if _, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(chakratest.NewStubProvider())); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("NewApp() = %v, want %q in it", err, want)
		}
	}
}
