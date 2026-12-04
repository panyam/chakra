package eval

import (
	"context"
	"math"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// A scenario's User picks each message after the scripted Turns, sees the
// conversation so far, and ends the run when it says it's done.
func TestScenarioUserDrivesTheConversation(t *testing.T) {
	var seen []string
	s := Scenario{
		Name:  "refund",
		Turns: []string{"I want a refund for order 7."},
		User: func(_ context.Context, conv []agent.Message) (string, bool, error) {
			last := conv[len(conv)-1]
			seen = append(seen, last.Text)
			if strings.Contains(last.Text, "Shall I go ahead?") {
				return "Yes, please.", false, nil
			}
			return "", true, nil
		},
	}
	p := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Order 7 qualifies. Shall I go ahead?"}, chakratest.StubTurn{Text: "Refunded."})
	results, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: p}, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[1].Case.Input != "Yes, please." || results[1].Turn.Text != "Refunded." {
		t.Fatalf("results = %+v, want the user's yes as a second turn", results)
	}
	if len(seen) != 2 {
		t.Errorf("User saw %v, want a call after each agent turn", seen)
	}
}

// MaxUserTurns caps a user that never says it's done.
func TestScenarioUserIsCapped(t *testing.T) {
	s := Scenario{
		Name:         "chatty",
		Turns:        []string{"hi"},
		MaxUserTurns: 2,
		User:         func(context.Context, []agent.Message) (string, bool, error) { return "and another thing", false, nil },
	}
	p := chakratest.NewStubProvider(chakratest.StubTurn{Text: "a"}, chakratest.StubTurn{Text: "b"}, chakratest.StubTurn{Text: "c"}, chakratest.StubTurn{Text: "d"})
	results, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: p}, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 {
		t.Errorf("%d turns, want the scripted one plus 2 from the user", len(results))
	}
}

// ModelUser asks a model to play the customer: the goal is its system
// prompt, the agent's replies are its user messages, and DONE ends it.
func TestModelUserPlaysTheCustomer(t *testing.T) {
	p := &recorder{reply: "Yes, go ahead."}
	u := ModelUser(p, "Get order 7 refunded.")
	next, done, err := u(context.Background(), []agent.Message{
		{Role: agent.RoleUser, Text: "I want a refund for order 7."},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "1", Name: "lookup_order"}}},
		{Role: agent.RoleTool, Text: "order 7: delivered"},
		{Role: agent.RoleAssistant, Text: "Shall I go ahead?"},
	})
	if err != nil || done || next != "Yes, go ahead." {
		t.Fatalf("= %q, %v, %v", next, done, err)
	}
	req := p.req
	if !strings.Contains(req.Instructions, "Get order 7 refunded.") {
		t.Errorf("instructions lack the goal: %q", req.Instructions)
	}
	if len(req.Messages) != 3 || req.Messages[0].Role != agent.RoleUser ||
		req.Messages[1].Role != agent.RoleAssistant || req.Messages[1].Text != "I want a refund for order 7." ||
		req.Messages[2].Role != agent.RoleUser || req.Messages[2].Text != "Shall I go ahead?" {
		t.Errorf("messages = %+v, want an opening user message, then the customer's as assistant and the agent's text as user, tools left out", req.Messages)
	}
	for _, reply := range []string{" DONE ", "DONE\nThanks for your help!", "DONE."} {
		p.reply = reply
		if _, done, _ := u(context.Background(), nil); !done {
			t.Errorf("%q didn't end the conversation", reply)
		}
	}
}

type recorder struct {
	reply string
	req   agent.ProviderRequest
}

func (r *recorder) Generate(_ context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	r.req = req
	return &agent.ProviderResponse{Text: r.reply}, nil
}

func (r *recorder) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: r.reply}).Stream(ctx, req)
}

// A suite case's User gets the provider its turns run on, as Scorers does,
// so a model-played customer can use the suite's model. A meter wraps it,
// so the case can report what the customer spent.
func TestSuiteCaseUserGetsTheProvider(t *testing.T) {
	p := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Shall I go ahead?"}, chakratest.StubTurn{Text: "Refunded."})
	var got agent.Provider
	suite := Suite{
		Config: agent.RunnerConfig{Provider: p},
		Cases: []SuiteCase{{
			Scenario: Scenario{Name: "refund", Turns: []string{"Refund order 7."}},
			User: func(up agent.Provider) User {
				got = up
				asked := false
				return func(context.Context, []agent.Message) (string, bool, error) {
					if asked {
						return "", true, nil
					}
					asked = true
					return "Yes.", false, nil
				}
			},
			Scorers: func(agent.Provider) []Scorer { return []Scorer{Contains("Refunded")} },
		}},
	}
	r := suite.Run(context.Background())
	if m, ok := got.(*userMeter); !ok || m.Provider != agent.Provider(p) {
		t.Errorf("User got %v, want a meter around the suite's provider", got)
	}
	if r.Passed != 1 {
		t.Errorf("the user's yes didn't reach the agent: %s", r)
	}
}

// The customer's view always alternates and ends on the agent, as
// Anthropic's API requires: two agent replies in a row (a refused answer
// and its retry) merge into one, and a turn that ended with no text gets a
// note in its place.
func TestModelUserSendsAnAlternatingConversation(t *testing.T) {
	p := &recorder{reply: "ok"}
	u := ModelUser(p, "goal")
	check := func(conv []agent.Message) {
		t.Helper()
		if _, _, err := u(context.Background(), conv); err != nil {
			t.Fatal(err)
		}
		ms := p.req.Messages
		for i := 1; i < len(ms); i++ {
			if ms[i].Role == ms[i-1].Role {
				t.Errorf("messages %d and %d are both %s: %+v", i-1, i, ms[i].Role, ms)
			}
		}
		if ms[len(ms)-1].Role != agent.RoleUser {
			t.Errorf("the last message is %s, want the agent's (user): %+v", ms[len(ms)-1].Role, ms)
		}
	}
	check([]agent.Message{
		{Role: agent.RoleUser, Text: "How long is the warranty?"},
		{Role: agent.RoleAssistant, Text: "One year."},
		{Role: agent.RoleSystem, Text: "Cite the page."},
		{Role: agent.RoleAssistant, Text: "One year [warranty]."},
	})
	check([]agent.Message{
		{Role: agent.RoleUser, Text: "Refund A1."},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "1", Name: "refund_order"}}},
		{Role: agent.RoleTool, Text: "error"},
	})
}

// What a model-played customer spends is reported as the case's UserUsage,
// apart from the turns' Usage, and the case's cost counts it.
func TestTheCustomersSpendIsCounted(t *testing.T) {
	p := chakratest.NewStubProvider(
		usageTurn("Shall I go ahead?", 100, 10), // agent
		usageTurn("Yes, please.", 40, 5),        // customer
		usageTurn("Refunded.", 200, 20),         // agent
		usageTurn("DONE", 60, 15),               // customer
	)
	suite := Suite{
		Config:    agent.RunnerConfig{Provider: p},
		ModelName: "m",
		Prices:    Prices{"m": {Input: 1, Output: 2}},
		Cases: []SuiteCase{{
			Scenario: Scenario{Name: "refund", Turns: []string{"Refund order 7."}},
			User:     func(up agent.Provider) User { return ModelUser(up, "Get order 7 refunded. Say yes if asked.") },
			Scorers:  func(agent.Provider) []Scorer { return []Scorer{Contains("Refunded")} },
		}},
	}
	r := suite.Run(context.Background())
	c := r.Cases[0]
	if !c.Pass {
		t.Fatalf("case failed: %s", r)
	}
	if got := c.Usage["m"]; got.InputTokens != 300 || got.OutputTokens != 30 {
		t.Errorf("usage = %+v, want only the agent's turns", c.Usage)
	}
	if got := c.UserUsage["m"]; got.InputTokens != 100 || got.OutputTokens != 20 {
		t.Errorf("user usage = %+v, want the customer's two replies", c.UserUsage)
	}
	if c.Cost == nil || math.Abs(*c.Cost-0.0005) > 1e-9 {
		t.Errorf("cost = %v, want $0.0005 for 400 input and 50 output tokens", c.Cost)
	}
	if !strings.Contains(r.String(), "customer 100 in / 20 out") {
		t.Errorf("the report doesn't show the customer's tokens:\n%s", r)
	}
}

// Each turn's Result carries the conversation up to its end, so a scorer
// can read an answer the agent gave before the customer said thanks.
func TestAResultCarriesTheConversation(t *testing.T) {
	s := Scenario{
		Name:    "warranty",
		History: []agent.Message{{Role: agent.RoleUser, Text: "earlier"}, {Role: agent.RoleAssistant, Text: "noted"}},
		Turns:   []string{"How long is the warranty?", "Thanks!"},
	}
	p := chakratest.NewStubProvider(chakratest.StubTurn{Text: "One year."}, chakratest.StubTurn{Text: "You're welcome."})
	results, err := RunScenario(context.Background(), agent.RunnerConfig{Provider: p}, s)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range Final(results).Conversation {
		texts = append(texts, m.Text)
	}
	want := []string{"earlier", "noted", "How long is the warranty?", "One year.", "Thanks!", "You're welcome."}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("final conversation = %q, want %q", texts, want)
	}
	if n := len(results[0].Conversation); n != 4 {
		t.Errorf("the first turn's conversation has %d messages, want 4: it ends at that turn", n)
	}
}
