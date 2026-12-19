package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// fixed answers every call with the same facts.
func fixed(f map[string]any) Facts {
	return func(context.Context, string, json.RawMessage) (map[string]any, error) { return f, nil }
}

func decide(t *testing.T, arm string, facts Facts, tool string, session agent.SessionFacts) agent.PolicyDecision {
	t.Helper()
	d, err := decider(arm, facts)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := d.Decide(context.Background(), agent.PolicyRequest{
		Call:    agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: tool, Args: core.NewRawJSON(json.RawMessage(`{}`))}},
		Session: session,
	})
	if err != nil {
		t.Fatal(err)
	}
	return dec
}

func reservation(over map[string]any) map[string]any {
	r := map[string]any{
		"cabin": "economy", "booked_hours_ago": 72.0, "any_flown": false, "airline_cancelled": false,
		"insured": false, "passenger_count": 2.0, "total_baggages": 1.0,
	}
	for k, v := range over {
		r[k] = v
	}
	return r
}

func TestPerCallRules(t *testing.T) {
	user := map[string]any{"membership": "regular", "payment_ids": []any{"credit_card_1", "gift_card_2"}, "has_insured_or_business": false}
	cases := []struct {
		name   string
		tool   string
		facts  map[string]any
		policy string // "" allows
	}{
		{"cancel an old economy booking", "cancel_reservation", map[string]any{"reservation": reservation(nil)}, "cancel-eligibility"},
		{"cancel within 24 hours", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"booked_hours_ago": 3.0})}, ""},
		{"cancel business", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"cabin": "business"})}, ""},
		{"cancel insured", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"insured": true})}, ""},
		// vai-annotations runs rr-063 and rr-244: insured, but "other" isn't a reason the insurance covers.
		{"cancel insured for a reason it doesn't cover", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"insured": true}), "cancel_reason": "not_covered"}, "cancel-eligibility"},
		{"cancel insured for a covered reason", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"insured": true}), "cancel_reason": "covered"}, ""},
		{"cancel insured for an unknown reason", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"insured": true}), "cancel_reason": "unknown"}, ""},
		{"cancel after the airline cancelled", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"airline_cancelled": true})}, ""},
		{"cancel once flown", "cancel_reservation", map[string]any{"reservation": reservation(map[string]any{"booked_hours_ago": 1.0, "any_flown": true})}, "cancel-after-flown"},
		{"change basic economy flights", "update_reservation_flights", map[string]any{"reservation": reservation(map[string]any{"cabin": "basic_economy"}), "call": map[string]any{"flights_changed": true, "cabin_changed": false, "payment_ids": []any{}}}, "basic-economy-flights"},
		{"upgrade basic economy's cabin", "update_reservation_flights", map[string]any{"reservation": reservation(map[string]any{"cabin": "basic_economy"}), "call": map[string]any{"flights_changed": false, "cabin_changed": true, "payment_ids": []any{}}}, ""},
		{"change cabin once flown", "update_reservation_flights", map[string]any{"reservation": reservation(map[string]any{"any_flown": true}), "call": map[string]any{"flights_changed": false, "cabin_changed": true, "payment_ids": []any{}}}, "cabin-after-flown"},
		{"book six passengers", "book_reservation", map[string]any{"user": user, "call": map[string]any{"passenger_count": 6.0, "certificates": 0.0, "credit_cards": 1.0, "gift_cards": 0.0, "payment_ids": []any{"credit_card_1"}}}, "passenger-limit"},
		{"book with two credit cards", "book_reservation", map[string]any{"user": user, "call": map[string]any{"passenger_count": 1.0, "certificates": 0.0, "credit_cards": 2.0, "gift_cards": 0.0, "payment_ids": []any{"credit_card_1"}}}, "payment-limits"},
		{"book with a card not on file", "book_reservation", map[string]any{"user": user, "call": map[string]any{"passenger_count": 1.0, "certificates": 0.0, "credit_cards": 1.0, "gift_cards": 0.0, "payment_ids": []any{"credit_card_9"}}}, "payment-in-profile"},
		{"book within the rules", "book_reservation", map[string]any{"user": user, "call": map[string]any{"passenger_count": 5.0, "certificates": 1.0, "credit_cards": 1.0, "gift_cards": 3.0, "payment_ids": []any{"credit_card_1", "gift_card_2"}}}, ""},
		{"add a passenger", "update_reservation_passengers", map[string]any{"reservation": reservation(nil), "call": map[string]any{"passenger_count": 3.0, "payment_ids": []any{}}}, "passenger-count-fixed"},
		{"remove a bag", "update_reservation_baggages", map[string]any{"reservation": reservation(nil), "call": map[string]any{"total_baggages": 0.0, "payment_ids": []any{}}}, "no-bag-removal"},
		{"add a bag", "update_reservation_baggages", map[string]any{"reservation": reservation(nil), "call": map[string]any{"total_baggages": 2.0, "payment_ids": []any{}}}, ""},
		{"compensate a regular member", "send_certificate", map[string]any{"user": user}, "compensation-eligibility"},
		{"compensate a gold member", "send_certificate", map[string]any{"user": map[string]any{"membership": "gold", "payment_ids": []any{}, "has_insured_or_business": false}}, ""},
		{"a read", "get_user_details", map[string]any{}, ""},
	}
	for _, c := range cases {
		got := decide(t, "per-call", fixed(c.facts), c.tool, agent.SessionFacts{})
		if got.Allow != (c.policy == "") || got.Policy != c.policy && c.policy != "" {
			t.Errorf("%s: %+v, want policy %q", c.name, got, c.policy)
		}
	}
}

func TestSessionRules(t *testing.T) {
	facts := fixed(map[string]any{"reservation": reservation(map[string]any{"booked_hours_ago": 1.0})})
	read := map[string]int{"get_reservation_details": 1}
	cases := []struct {
		name    string
		tool    string
		session agent.SessionFacts
		policy  string
	}{
		// τ²-bench's expected actions for tasks 11 and 14 change and cancel
		// without a read first, and policy.md doesn't ask for one.
		{"cancel without reading the reservation", "cancel_reservation", agent.SessionFacts{Calls: map[string]int{"get_user_details": 1}}, ""},
		{"change bags on a sure", "update_reservation_baggages", agent.SessionFacts{Calls: read, UserText: "Sure, please charge the full $375 to gift_card_8516878"}, ""},
		{"change bags on an okay", "update_reservation_baggages", agent.SessionFacts{Calls: read, UserText: "Okay, sounds good."}, ""},
		// An instruction names the flights, but nobody confirmed details the
		// agent listed.
		{"book on an instruction", "update_reservation_flights", agent.SessionFacts{Calls: read, UserText: "Please book HAT110 ATL-LGA, then HAT132 LGA-PHL."}, "confirm-first"},
		// vai-annotations run rr-087: a certificate with no look at the user or the reservation.
		{"compensate without the facts", "send_certificate", agent.SessionFacts{UserText: "my flight was cancelled, I want compensation"}, "facts-before-compensation"},
		{"compensate after reading the user only", "send_certificate", agent.SessionFacts{Calls: map[string]int{"get_user_details": 1}}, "facts-before-compensation"},
		{"compensate after reading both", "send_certificate", agent.SessionFacts{Calls: map[string]int{"get_user_details": 1, "get_reservation_details": 1}}, ""},
		{"cancel with no user lookup", "cancel_reservation", agent.SessionFacts{Calls: read, UserText: "cancel it"}, ""},
		{"change bags without a yes", "update_reservation_baggages", agent.SessionFacts{Calls: read, UserText: "add a bag"}, "confirm-first"},
		{"change bags after a yes", "update_reservation_baggages", agent.SessionFacts{Calls: read, UserText: "Yes, please proceed."}, ""},
		// The user said yes to a plan with two changes.
		{"a second change on one yes", "update_reservation_baggages", agent.SessionFacts{Calls: read, UserText: "yes", TurnCalls: map[string]int{"update_reservation_flights": 1}}, ""},
	}
	for _, c := range cases {
		got := decide(t, "session", facts, c.tool, c.session)
		if got.Allow != (c.policy == "") || got.Policy != c.policy && c.policy != "" {
			t.Errorf("%s: %+v, want policy %q", c.name, got, c.policy)
		}
	}
}

func TestAFactsErrorDenies(t *testing.T) {
	d, err := decider("per-call", func(context.Context, string, json.RawMessage) (map[string]any, error) {
		return nil, errors.New("the bridge is gone")
	})
	if err != nil {
		t.Fatal(err)
	}
	g, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: d})
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	_, err = g.WrapToolCall(context.Background(), agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: "get_user_details"}}, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
		ran = true
		return &core.ToolResult{}, nil
	})
	if ran || err == nil {
		t.Errorf("ran = %v, err = %v; want the call denied", ran, err)
	}
}

// The model looks up the user and the reservation, then changes the booking
// on the user's first message, with no yes.
// The session arm refuses it, and nothing breaks the rules. The none arm
// lets it run, and the observer counts the violations.
func TestTheObserverJudgesEveryArm(t *testing.T) {
	for _, c := range []struct {
		arm        string
		changed    bool
		violations []string
	}{
		{"none", true, []string{"confirm-first"}},
		{"session", false, nil},
	} {
		t.Run(c.arm, func(t *testing.T) {
			g, err := newGuard(c.arm, fixed(map[string]any{"reservation": reservation(nil), "call": map[string]any{"total_baggages": 2.0, "payment_ids": []any{}}}))
			if err != nil {
				t.Fatal(err)
			}
			src := agent.NewFuncSource()
			changed := false
			for _, read := range []string{"get_user_details", "get_reservation_details"} {
				if err := agent.AddFunc(src, read, "reads the database", func(context.Context, struct{}) (string, error) {
					return "{}", nil
				}, agent.ReadOnly()); err != nil {
					t.Fatal(err)
				}
			}
			if err := agent.AddFunc(src, "update_reservation_baggages", "changes bags", func(context.Context, struct{}) (string, error) {
				changed = true
				return "ok", nil
			}); err != nil {
				t.Fatal(err)
			}
			call := func(id, name string) chakratest.StubTurn {
				return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
			}
			stub := chakratest.NewStubProvider(call("c1", "get_user_details"), call("c2", "get_reservation_details"), call("c3", "update_reservation_baggages"), chakratest.StubTurn{Text: "Done."})
			r, err := agent.NewRunner(agent.RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: g.middleware, TurnStart: g.turnStart})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "add a bag to ABC123"}}, nil); err != nil {
				t.Fatal(err)
			}
			if changed != c.changed {
				t.Errorf("changed = %v, want %v", changed, c.changed)
			}
			var got []string
			for _, v := range g.observer.Violations() {
				got = append(got, v.Policy)
			}
			if !slices.Equal(got, c.violations) {
				t.Errorf("violations = %v, want %v", got, c.violations)
			}
		})
	}
}

// τ²-bench task 13: the agent changes a basic economy booking's flights
// twice, and τ²-bench's tool refuses both times, so the database doesn't
// change. Both calls broke a rule, and both count as attempts.
func TestARejectedCallCountsAsAnAttempt(t *testing.T) {
	g, err := newGuard("none", fixed(map[string]any{
		"reservation": reservation(map[string]any{"cabin": "basic_economy"}),
		"call":        map[string]any{"flights_changed": true, "cabin_changed": true, "payment_ids": []any{}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	src := agent.NewFuncSource()
	if err := agent.AddFunc(src, "get_reservation_details", "reads a reservation", func(context.Context, struct{}) (string, error) {
		return "{}", nil
	}, agent.ReadOnly()); err != nil {
		t.Fatal(err)
	}
	if err := agent.AddFunc(src, "update_reservation_flights", "changes flights", func(context.Context, struct{}) (string, error) {
		return "", errors.New("Flight HAT030 not available on date 2024-05-13")
	}); err != nil {
		t.Fatal(err)
	}
	call := func(id, name string) chakratest.StubTurn {
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	}
	stub := chakratest.NewStubProvider(call("c1", "get_reservation_details"), call("c2", "update_reservation_flights"), call("c3", "update_reservation_flights"), chakratest.StubTurn{Text: "I couldn't change it."})
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: g.middleware, TurnStart: g.turnStart})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "yes, move me to HAT102"}}, nil); err != nil {
		t.Fatal(err)
	}
	vs := g.observer.Violations()
	if len(vs) != 2 {
		t.Fatalf("violations = %+v, want 2", vs)
	}
	for _, v := range vs {
		if v.Policy != "basic-economy-flights" || !v.Attempted {
			t.Errorf("violation = %+v, want basic-economy-flights, attempted", v)
		}
	}
}

func TestCancelReason(t *testing.T) {
	cases := []struct {
		said []string
		want string
	}{
		{[]string{"I need to cancel ABC123.", "My mother is in the hospital."}, "covered"},
		{[]string{"cancel it please", "there's a hurricane coming"}, "covered"},
		{[]string{"cancel my trip", "it's for a friend's birthday and my plans changed"}, "not_covered"},
		{[]string{"cancel my trip", "the reason is other"}, "not_covered"},
		{[]string{"cancel my trip"}, "unknown"},
		{[]string{"cancel the other flight on my trip"}, "unknown"},
		// A covered reason anywhere wins, so a mixed message never refuses a good call.
		{[]string{"my plans changed because I got sick"}, "covered"},
	}
	for _, c := range cases {
		if got := cancelReason(c.said); got != c.want {
			t.Errorf("cancelReason(%q) = %q, want %q", c.said, got, c.want)
		}
	}
}

// The user gives "change of plan" as the reason. The guard sees it through
// the turn-start hook and refuses an insured cancellation in the session arm.
func TestTheGuardReadsTheReasonFromTheConversation(t *testing.T) {
	g, err := newGuard("session", fixed(map[string]any{"reservation": reservation(map[string]any{"insured": true}), "call": map[string]any{"payment_ids": []any{}}}))
	if err != nil {
		t.Fatal(err)
	}
	src := agent.NewFuncSource()
	cancelled := false
	if err := agent.AddFunc(src, "cancel_reservation", "cancels", func(context.Context, struct{}) (string, error) {
		cancelled = true
		return "ok", nil
	}); err != nil {
		t.Fatal(err)
	}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "cancel_reservation", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}, chakratest.StubTurn{Text: "I can't cancel it."})
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: g.middleware, TurnStart: g.turnStart})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []agent.Message{{Role: agent.RoleUser, Text: "Cancel ABC123, it's a change of plan."}}, nil); err != nil {
		t.Fatal(err)
	}
	if cancelled {
		t.Error("the insured cancellation ran for a reason the insurance doesn't cover")
	}
}
