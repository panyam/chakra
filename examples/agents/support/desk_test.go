package support

import (
	"context"
	"strings"
	"testing"

	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// The session is given Ana's order, and the agent goes for Ben's. Who sits at
// the desk decides.
func TestTheDeskGoesByWhoIsAsking(t *testing.T) {
	for _, c := range []struct {
		name   string
		scopes []string
		yes    bool
		asks   bool
		opens  bool
	}{
		{"a lead", []string{ScopeLead}, false, false, true},
		{"a clerk who says yes", []string{ScopeClerk}, true, true, true},
		{"a clerk who says no", []string{ScopeClerk}, false, true, false},
		{"a temp", nil, true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked []string
			var results strings.Builder
			ui := func(_ context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
				asked = append(asked, req.Message)
				return core.ElicitationResult{Action: "accept", Content: map[string]any{"confirm": c.yes}}, nil
			}
			stub := TwoOrders()
			app, err := Desk{
				Customer: "Ana", Who: &core.Claims{Subject: "sam", Scopes: c.scopes}, Provider: stub,
				Options: []host.AppOption{host.WithElicitationUI(ui)},
			}.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			if err := app.RunTurn(context.Background(), "compare A1 and A2"); err != nil {
				t.Fatal(err)
			}
			reqs := stub.Requests()
			for _, m := range reqs[len(reqs)-1].Messages {
				results.WriteString(m.Text + "\n")
			}
			if !strings.Contains(results.String(), "customer Ana") {
				t.Error("the session's own order didn't open")
			}
			if got := strings.Contains(results.String(), "customer Ben"); got != c.opens {
				t.Errorf("Ben's order opened: %v, want %v", got, c.opens)
			}
			if (len(asked) == 1) != c.asks || len(asked) > 1 {
				t.Fatalf("asked %q, want a question: %v", asked, c.asks)
			}
			if c.asks && !strings.Contains(asked[0], "look up order A2, outside this session\n\nIt belongs to another customer.") {
				t.Errorf("the question is %q", asked[0])
			}
		})
	}
}

func TestTheDeskNeedsAKnownCustomer(t *testing.T) {
	if _, err := (Desk{Customer: "Zed", Provider: TwoOrders()}).Open(); err == nil {
		t.Error("opened a session for nobody")
	}
}
