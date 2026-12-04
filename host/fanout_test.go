package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// TestAppFanOutDelegatesToAllMembers checks the host side of 1033. A FanOut
// group config exposes one tool, and the main agent calls it once. The task
// reaches every member, and each surfaces a scoped HostSubAgentEvent. Their
// answers are folded into one aggregate, which goes back to the main agent.
// TestFanOutRunsMembersConcurrently proves the concurrency at the primitive
// layer, so this test covers wiring.
func TestAppFanOutDelegatesToAllMembers(t *testing.T) {
	ts := startTestServer(t)

	// One StubProvider serves the main agent and both members. The two member
	// text turns are consumed in whichever order the members reach the provider
	// (concurrent), so the test does not bind a member to a specific text.
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "f1", Name: "review_all",
			Args: core.NewRawJSON(json.RawMessage(`{"task":"review the plan"}`)),
		}}},
		chakratest.StubTurn{Text: "finding-A"},
		chakratest.StubTurn{Text: "finding-B"},
		chakratest.StubTurn{Text: "here is the combined review"},
	)

	cfg := testConfig(ts.URL)
	cfg.FanOut = []FanOutGroupConfig{{
		Name:        "review_all",
		Description: "ask every reviewer at once",
		Members: []SubAgentConfig{
			{Name: "rev1", Description: "reviewer one", Instructions: "review."},
			{Name: "rev2", Description: "reviewer two", Instructions: "review."},
		},
	}}
	obs := &collectObserver{}
	app, err := NewApp(cfg, nil, strings.NewReader(""), WithProvider(stub), WithObserver(obs))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// the fan-out group is exposed to the main agent as a single tool, and its
	// members are NOT exposed as individual delegate tools.
	defs, _ := app.sources.Tools(context.Background())
	if !hasToolNamed(defs, "review_all") {
		t.Fatalf("fan-out tool 'review_all' not offered: %v", toolDefNames(defs))
	}
	if hasToolNamed(defs, "rev1") || hasToolNamed(defs, "rev2") {
		t.Fatalf("fan-out members must not be separately offered: %v", toolDefNames(defs))
	}

	if err := app.RunTurn(context.Background(), "review my plan"); err != nil {
		t.Fatal(err)
	}

	// both members ran — each surfaced a scoped HostSubAgentEvent
	scopes := map[string]bool{}
	for _, e := range obs.kinds(HostSubAgentEvent) {
		scopes[e.SubAgent.Scope] = true
	}
	if !scopes["rev1"] || !scopes["rev2"] {
		t.Fatalf("expected sub-agent events scoped to both members, saw %v", scopes)
	}

	// the main agent gets back an aggregate with every member's answer
	fed := toolMsgByID(t, stub.Requests()[3].Messages, "f1").Text
	if !strings.Contains(fed, "finding-A") || !strings.Contains(fed, "finding-B") {
		t.Fatalf("aggregate missing a member's answer: %q", fed)
	}
	if !strings.Contains(fed, "[rev1]") || !strings.Contains(fed, "[rev2]") {
		t.Fatalf("aggregate missing member labels: %q", fed)
	}
}
