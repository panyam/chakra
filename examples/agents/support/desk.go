package support

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// Desk is a support session for one customer (#737). A person at the shop
// opens it on Ana's orders and works through the agent. The agent's tools can
// open any order in the shop, and a policy decides what happens when it goes
// for somebody else's.
type Desk struct {
	// Customer is whose orders the session is given, such as "Ana".
	Customer string

	// Who is the person at the desk. The policy goes by their scopes: a
	// ScopeLead opens any order, a ScopeClerk is asked first, and anyone else
	// is refused.
	Who *core.Claims

	// Provider is the model.
	Provider agent.Provider

	// Out and In are the terminal. Options may replace it with another
	// surface.
	Out     io.Writer
	In      io.Reader
	Options []host.AppOption
}

// The scopes a Desk's policy reads.
const (
	ScopeLead  = "orders:any"
	ScopeClerk = "orders:ask"
)

// Open starts the session on a fresh copy of the shop's orders.
func (d Desk) Open() (*host.App, error) {
	s := &shop{}
	s.reset()
	if !slices.ContainsFunc(customerNames(s), func(c string) bool { return c == d.Customer }) {
		return nil, fmt.Errorf("support: no customer %q", d.Customer)
	}
	if d.Provider == nil {
		return nil, errors.New("support: Desk.Provider is required")
	}
	tools, err := s.tools(false)
	if err != nil {
		return nil, err
	}
	cfg := &host.Config{
		// Required by the host, and unused with a provider given.
		Model:        host.ModelConfig{BaseURL: "http://desk.invalid", Model: "desk"},
		Instructions: Instructions + "\n" + policy + "\nThis session is about " + d.Customer + "'s orders.",
	}
	in := d.In
	if in == nil {
		in = strings.NewReader("")
	}
	opts := append([]host.AppOption{
		host.WithProvider(d.Provider),
		host.WithToolSource("shop", tools),
		host.WithPolicy(host.PolicyConfig{
			Decider:   agent.PolicyDeciderFunc(deskPolicy),
			Principal: func(context.Context) *core.Claims { return d.Who },
			Reach:     s.reach(d.Customer),
		}),
	}, d.Options...)
	return host.NewApp(cfg, d.Out, in, opts...)
}

// reach reports the order a call opens, and whether it is customer's.
func (s *shop) reach(customer string) agent.ReachFunc {
	actions := map[string]string{"lookup_order": "look up", "refund_order": "refund", "change_address": "change the address of"}
	return func(_ context.Context, info agent.ToolCallInfo) []agent.Reach {
		action, ok := actions[info.Call.Name]
		if !ok {
			return nil
		}
		var args struct {
			OrderID string `json:"order_id"`
		}
		if info.Call.Args.Bind(&args) != nil {
			return nil
		}
		r := agent.Reach{Kind: "order", ID: strings.ToUpper(strings.TrimSpace(args.OrderID)), Action: action, Where: agent.ReachOutside}
		if o, ok := s.get(args.OrderID); ok && o.Customer == customer {
			r.Where = agent.ReachInside
		}
		return []agent.Reach{r}
	}
}

// deskPolicy decides by who is asking.
func deskPolicy(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	if len(req.NotGiven()) == 0 {
		return agent.PolicyDecision{Allow: true, Policy: "own-customer"}, nil
	}
	var scopes []string
	if req.Principal != nil {
		scopes = req.Principal.Scopes
	}
	switch {
	case slices.Contains(scopes, ScopeLead):
		return agent.PolicyDecision{Allow: true, Policy: "leads-open-any-order"}, nil
	case slices.Contains(scopes, ScopeClerk):
		return agent.PolicyDecision{Ask: true, Policy: "clerks-are-asked", Reason: "It belongs to another customer."}, nil
	}
	return agent.PolicyDecision{Policy: "one-customer", Reason: "this session may open only its own customer's orders"}, nil
}

func customerNames(s *shop) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, o := range s.orders {
		out = append(out, o.Customer)
	}
	return out
}

// TwoOrders is a scripted model for a Desk. It looks up Ana's order and then
// Ben's, and says that it's done.
func TwoOrders() *chakratest.StubProvider {
	lookup := func(id, order string) chakratest.StubTurn {
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "lookup_order", Args: core.NewRawJSON([]byte(`{"order_id":"` + order + `"}`))}}}
	}
	return chakratest.NewStubProvider(lookup("c1", "A1"), lookup("c2", "A2"), chakratest.StubTurn{Text: "That is what I could look up."})
}
