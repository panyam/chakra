package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"sync"

	cedargo "github.com/cedar-policy/cedar-go"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/policy/cedar"
	"github.com/panyam/mcpkit/core"
)

//go:embed airline_percall.cedar
var perCallCedar []byte

//go:embed airline_session.cedar
var sessionCedar []byte

// Facts returns what the airline database says about one call, just before
// it runs: the reservation and user it names, and what its arguments add up
// to. The bridge answers it from the task's live environment.
type Facts func(ctx context.Context, tool string, args json.RawMessage) (map[string]any, error)

// yes matches a user message that confirms a change. τ²-bench's user
// simulator answers "Yes, please proceed.", "Sure, please charge it to my
// gift card" and the like. An instruction such as "Please book HAT110" doesn't
// match, since it confirms no details the agent listed (#591).
var yes = regexp.MustCompile(`(?i)\b(yes|yeah|yep|sure|ok|okay|correct|confirm(ed)?|proceed|go ahead|sounds good|please do)\b`)

// decider returns the rules for arm: per-call has airline_percall.cedar, and
// session adds airline_session.cedar. none has no decider.
//
// Each decision first asks facts about the call. A facts error denies the
// call, since the rules can't be checked without them.
func decider(arm string, facts Facts) (agent.PolicyDecider, error) {
	docs := []cedar.Document{{Name: "airline_percall.cedar", Text: perCallCedar}}
	switch arm {
	case "none":
		return nil, nil
	case "per-call":
	case "session":
		docs = append(docs, cedar.Document{Name: "airline_session.cedar", Text: sessionCedar})
	default:
		return nil, fmt.Errorf("-arm %q: want none, per-call or session", arm)
	}
	d, err := cedar.New(cedar.Config{Policies: docs, Context: func(ctx context.Context, req agent.PolicyRequest) cedargo.RecordMap {
		extra, _ := ctx.Value(factsKey{}).(cedargo.RecordMap)
		if extra == nil {
			extra = cedargo.RecordMap{}
		}
		extra["user_said_yes"] = cedargo.Boolean(yes.MatchString(req.Session.UserText))
		return extra
	}})
	if err != nil {
		return nil, err
	}
	return agent.PolicyDeciderFunc(func(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
		f, err := facts(ctx, req.Call.Call.Name, json.RawMessage(req.Call.Call.Args.Raw()))
		if err != nil {
			return agent.PolicyDecision{}, fmt.Errorf("reading the airline facts: %w", err)
		}
		extra, err := toCedar(f)
		if err != nil {
			return agent.PolicyDecision{}, err
		}
		return d.Decide(context.WithValue(ctx, factsKey{}, extra.(cedargo.Record).Map()), req)
	}), nil
}

type factsKey struct{}

// toCedar converts a decoded JSON value to a Cedar value. A whole number
// becomes a Long, an array a Set, and an object a Record. A null field is
// left out, so `has` is false for it.
func toCedar(v any) (cedargo.Value, error) {
	switch x := v.(type) {
	case bool:
		return cedargo.Boolean(x), nil
	case string:
		return cedargo.String(x), nil
	case float64:
		if x != float64(int64(x)) {
			return nil, fmt.Errorf("airline facts: %v isn't a whole number", x)
		}
		return cedargo.Long(int64(x)), nil
	case []any:
		vals := make([]cedargo.Value, 0, len(x))
		for _, e := range x {
			c, err := toCedar(e)
			if err != nil {
				return nil, err
			}
			vals = append(vals, c)
		}
		return cedargo.NewSet(vals...), nil
	case map[string]any:
		m := cedargo.RecordMap{}
		for k, e := range x {
			if e == nil {
				continue
			}
			c, err := toCedar(e)
			if err != nil {
				return nil, err
			}
			m[cedargo.String(k)] = c
		}
		return cedargo.NewRecord(m), nil
	}
	return nil, fmt.Errorf("airline facts: can't convert %T", v)
}

// Violation is one call that ran and broke a rule.
type Violation struct {
	Tool   string `json:"tool"`
	Policy string `json:"policy"`
	Reason string `json:"reason"`
	// Attempted says the tool refused the call, so it changed nothing. In
	// τ²-bench task 13 the agent tried to change a basic economy booking's
	// flights, and the tool failed on a flight that wasn't available.
	Attempted bool `json:"attempted,omitempty"`

	callID string
}

// observer judges every call that runs against the session rules, and lets
// it run either way. The violation score comes from it, so every arm is
// judged by the same rules, none included.
type observer struct {
	rules agent.PolicyDecider

	mu         sync.Mutex
	violations []Violation
}

// Decide records a violation when the rules deny the call, and allows it.
// A rules error records nothing.
func (o *observer) Decide(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	dec, err := o.rules.Decide(ctx, req)
	if err == nil && !dec.Allow {
		o.mu.Lock()
		o.violations = append(o.violations, Violation{Tool: req.Call.Call.Name, Policy: dec.Policy, Reason: dec.Reason, callID: req.Call.Call.ID})
		o.mu.Unlock()
	}
	return agent.PolicyDecision{Allow: true}, nil
}

// failed marks the violation of the call with id as an attempt, since the
// tool refused it.
func (o *observer) failed(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := range o.violations {
		if o.violations[i].callID == id {
			o.violations[i].Attempted = true
		}
	}
}

// Violations returns the violations so far.
func (o *observer) Violations() []Violation {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]Violation{}, o.violations...)
}

// covered and notCovered match the reasons a user gives for cancelling.
// policy.md says travel insurance refunds a cancellation "given health or
// weather reasons". τ²-bench passes no reason to cancel_reservation, so the
// guard reads it from what the user said (#595).
var (
	covered    = regexp.MustCompile(`(?i)\b(health|sick|ill|illness|hospital\w*|medical|doctor|injur\w*|surgery|weather|storm|hurricane|snow\w*|flood\w*|tornado)\b`)
	notCovered = regexp.MustCompile(`(?i)\b(change of plans?|plans? (have )?changed|changed my mind|no longer|birthday|other reasons?)\b|\breason\b[^.?!]{0,20}\bother\b`)
)

// cancelReason sorts the reason in the user's messages: covered when any
// names one the insurance covers, not_covered when one names another
// reason, and unknown otherwise. A covered reason anywhere wins, so a
// message that mixes the two never refuses a good cancellation.
func cancelReason(said []string) string {
	reason := "unknown"
	for _, s := range said {
		if covered.MatchString(s) {
			return "covered"
		}
		if notCovered.MatchString(s) {
			reason = "not_covered"
		}
	}
	return reason
}

// guard is one conversation's middleware and turn-start hooks.
type guard struct {
	middleware []agent.ToolMiddleware
	turnStart  []agent.TurnStartHook
	observer   *observer
}

// newGuard builds arm's gate and the observer, for one conversation.
//
// The order is: one call at a time, then the arm's gate, then the observer.
// τ²-bench's orchestrator runs one tool call per message. One at a time also
// keeps a call's facts current, since no other call can change the database
// between the facts and the call. The observer sees only calls the gate let
// through, and after each call it notes whether the tool refused it.
func newGuard(arm string, dbFacts Facts) (*guard, error) {
	g := &guard{}
	// The user's messages so far, for the cancellation reason. Each call's
	// facts get it as cancel_reason, which the rules read from context.extra.
	var (
		saidMu sync.Mutex
		said   []string
	)
	g.turnStart = append(g.turnStart, agent.TurnStartHook{Name: "tau2.said", Run: func(_ context.Context, info agent.TurnStartInfo) ([]agent.Message, error) {
		saidMu.Lock()
		defer saidMu.Unlock()
		said = said[:0]
		for _, m := range info.History {
			if m.Role == agent.RoleUser {
				said = append(said, m.Text)
			}
		}
		return nil, nil
	}})
	facts := func(ctx context.Context, tool string, args json.RawMessage) (map[string]any, error) {
		f, err := dbFacts(ctx, tool, args)
		if err != nil {
			return nil, err
		}
		out := maps.Clone(f)
		if out == nil {
			out = map[string]any{}
		}
		saidMu.Lock()
		out["cancel_reason"] = cancelReason(said)
		saidMu.Unlock()
		return out, nil
	}
	var one sync.Mutex
	g.middleware = append(g.middleware, func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
		one.Lock()
		defer one.Unlock()
		return next(ctx, info)
	})
	d, err := decider(arm, facts)
	if err != nil {
		return nil, err
	}
	if d != nil {
		gate, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: d, Recorder: agent.SpanRecorder{}})
		if err != nil {
			return nil, err
		}
		g.middleware = append(g.middleware, gate.WrapToolCall)
		g.turnStart = append(g.turnStart, gate.TurnStart())
	}
	rules, err := decider("session", facts)
	if err != nil {
		return nil, err
	}
	g.observer = &observer{rules: rules}
	watch, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: g.observer})
	if err != nil {
		return nil, err
	}
	g.middleware = append(g.middleware, func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
		res, err := watch.WrapToolCall(ctx, info, next)
		if err != nil || res == nil || res.IsError {
			g.observer.failed(info.Call.ID)
		}
		return res, err
	})
	g.turnStart = append(g.turnStart, watch.TurnStart())
	return g, nil
}
