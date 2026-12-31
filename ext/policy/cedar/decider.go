// Package cedar is an agent.PolicyDecider that evaluates Cedar policies
// through cedar-go (#561).
//
// Each tool call becomes one Cedar request:
//
//   - principal: User::"<core.PrincipalFor(claims)>", with a scopes Set. A
//     run with no principal gets User::"" and no scopes. Config.Parents
//     supplies the entity's parents, such as Group::"admins", and
//     Config.Entities the groups' own parents.
//   - action: Action::"<tool name>".
//   - resource: Tool::"<tool name>", with read_only, destructive and
//     idempotent Booleans from the tool's annotations.
//   - context.args: the call's arguments. A JSON string, boolean or object
//     keeps its type, a whole number becomes a Long, any other number a
//     decimal, and an array a Set. A null field is left out, so `has` is
//     false for it.
//   - context.session: saw_untrusted, seen (a Set of {tool, provenance}),
//     calls (a record of how often each tool ran), user_text (the user's
//     latest message, "" without the gate's TurnStart hook), and turn_calls
//     (calls since that message, in the same shape as calls).
//     started_by is "user", "event" or "session", and "" without the hook.
//   - context.reach: what the call touches (agent.Reach). outside and unknown
//     are Booleans, and items is a Set of {kind, id, action, where}. unknown
//     says that the tool can't tell what the call touches.
//   - context.extra: whatever Config.Context returns, and an empty record
//     without it.
//
// Cedar denies a request no policy permits, so a policy file that means
// "allow unless" starts with `permit(principal, action, resource);`.
//
// Two annotations describe the decision. @id("...") sets
// PolicyDecision.Policy, and @reason("...") sets the text the model reads
// when the policy denies a call. A policy without @id gets "<document>#<n>".
//
// Cedar only permits and forbids. @answer("ask") on a forbid policy asks the
// user instead (agent.PolicyDecision.Ask). Another forbid that matches the
// same call still denies it.
package cedar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"

	cedargo "github.com/cedar-policy/cedar-go"
	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Document is one file of Cedar policies.
type Document struct {
	// Name appears in positions and in the IDs of policies without @id.
	Name string

	// Text is the policies in Cedar's language.
	Text []byte
}

// Config configures a Decider.
type Config struct {
	// Policies are the Cedar documents, in order. When several forbid
	// policies deny one call, the decision names the first in this order.
	Policies []Document

	// Parents returns the principal's parent entities, such as its groups,
	// so a policy can say `principal in Group::"admins"`. core.Claims has no
	// groups, so the host looks them up. Nil gives the principal no parents.
	Parents func(ctx context.Context, principal *core.Claims) []cedargo.EntityUID

	// Entities are more entities for every request, such as groups and the
	// groups they sit in. With Group::"oncall" here, inside Group::"admins",
	// a principal whose Parents give oncall is `in Group::"admins"` too.
	// Cedar follows the nesting, so a host lists each group's own parents
	// and not the closure. An entry for the principal or the tool is
	// ignored. The Decider reads the map and never changes it.
	Entities cedargo.EntityMap

	// Context returns fields for context.extra. A host uses it for a value
	// Cedar can't derive. Cedar has no "any element matches" test, for
	// example, so a host joins a command's argv into one string that `like`
	// can search. Nil leaves context.extra empty.
	Context func(ctx context.Context, req agent.PolicyRequest) cedargo.RecordMap
}

// Decider is an agent.PolicyDecider backed by Cedar. Its methods are safe to
// call from any goroutine.
type Decider struct {
	cfg      Config
	policies *cedargo.PolicySet
	order    map[cedargo.PolicyID]int
	reasons  map[cedargo.PolicyID]string
	asks     map[cedargo.PolicyID]bool
}

var _ agent.PolicyDecider = (*Decider)(nil)

const (
	annotationID     = "id"
	annotationReason = "reason"
	annotationAnswer = "answer"
)

// New parses cfg.Policies. It fails on a parse error, on two policies with
// one ID, and when there are no policies at all.
func New(cfg Config) (*Decider, error) {
	d := &Decider{
		cfg:      cfg,
		policies: cedargo.NewPolicySet(),
		order:    map[cedargo.PolicyID]int{},
		reasons:  map[cedargo.PolicyID]string{},
		asks:     map[cedargo.PolicyID]bool{},
	}
	for _, doc := range cfg.Policies {
		list, err := cedargo.NewPolicyListFromBytes(doc.Name, doc.Text)
		if err != nil {
			return nil, fmt.Errorf("cedar: %s: %w", doc.Name, err)
		}
		for i, p := range list {
			id := cedargo.PolicyID(fmt.Sprintf("%s#%d", doc.Name, i))
			if v, ok := p.Annotations()[annotationID]; ok {
				id = cedargo.PolicyID(v)
			}
			if !d.policies.Add(id, p) {
				return nil, fmt.Errorf("cedar: %s: two policies have the ID %q", doc.Name, id)
			}
			if v, ok := p.Annotations()[annotationAnswer]; ok {
				if v != "ask" || p.Effect() != cedargo.Forbid {
					return nil, fmt.Errorf("cedar: %s: policy %s has @answer(%q); only @answer(\"ask\") on a forbid means anything", doc.Name, id, v)
				}
				d.asks[id] = true
			}
			d.order[id] = len(d.order)
			d.reasons[id] = string(p.Annotations()[annotationReason])
		}
	}
	if len(d.order) == 0 {
		return nil, errors.New("cedar: Config.Policies has no policies")
	}
	return d, nil
}

// Decide evaluates req against the policies.
//
// A forbid policy that matches denies the call, and the decision names it.
// When every forbid that matches has @answer("ask"), the decision asks.
// When no forbid matches, Decide fails closed: if any policy raised an
// evaluation error, such as reading an argument the call didn't send, it
// returns an error, and the gate denies the call. Cedar alone would skip that
// policy, so a forbid that errored would let the call through. A call no
// permit matches is denied with an empty Policy.
func (d *Decider) Decide(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	creq, entities, err := d.request(ctx, req)
	if err != nil {
		return agent.PolicyDecision{}, err
	}
	decision, diag := d.policies.IsAuthorized(entities, creq)

	denials := slices.DeleteFunc(slices.Clone(diag.Reasons), func(r cedargo.DiagnosticReason) bool { return d.asks[r.PolicyID] })
	if decision == cedargo.Deny && len(denials) > 0 {
		id := d.first(denials)
		reason := d.reasons[id]
		if reason == "" {
			reason = fmt.Sprintf("policy %s forbids %s", id, req.Call.Call.Name)
		}
		return agent.PolicyDecision{Policy: string(id), Reason: reason}, nil
	}
	if len(diag.Errors) > 0 {
		e := diag.Errors[0]
		return agent.PolicyDecision{}, fmt.Errorf("cedar policy %s: %s", e.PolicyID, e.Message)
	}
	if decision == cedargo.Deny && len(diag.Reasons) > 0 {
		id := d.first(diag.Reasons)
		return agent.PolicyDecision{Ask: true, Policy: string(id), Reason: d.reasons[id]}, nil
	}
	if decision == cedargo.Deny {
		return agent.PolicyDecision{Reason: "no policy permits " + req.Call.Call.Name}, nil
	}
	return agent.PolicyDecision{Allow: true, Policy: string(d.first(diag.Reasons))}, nil
}

// first returns the reason's policy that comes first in Config.Policies.
func (d *Decider) first(reasons []cedargo.DiagnosticReason) cedargo.PolicyID {
	ids := make([]cedargo.PolicyID, 0, len(reasons))
	for _, r := range reasons {
		ids = append(ids, r.PolicyID)
	}
	sort.Slice(ids, func(i, j int) bool { return d.order[ids[i]] < d.order[ids[j]] })
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func (d *Decider) request(ctx context.Context, req agent.PolicyRequest) (cedargo.Request, cedargo.EntityMap, error) {
	call := req.Call
	args, err := argsRecord(call.Call.Args.Raw())
	if err != nil {
		return cedargo.Request{}, nil, fmt.Errorf("cedar: the arguments of %s: %w", call.Call.Name, err)
	}
	extra := cedargo.RecordMap{}
	if d.cfg.Context != nil {
		if m := d.cfg.Context(ctx, req); m != nil {
			extra = m
		}
	}

	principal := cedargo.NewEntityUID("User", cedargo.String(core.PrincipalFor(req.Principal)))
	var scopes []cedargo.Value
	if req.Principal != nil {
		for _, s := range req.Principal.Scopes {
			scopes = append(scopes, cedargo.String(s))
		}
	}
	var parents []cedargo.EntityUID
	if d.cfg.Parents != nil {
		parents = d.cfg.Parents(ctx, req.Principal)
	}
	resource := cedargo.NewEntityUID("Tool", cedargo.String(call.Call.Name))

	entities := cedargo.EntityMap{
		principal: {
			UID:        principal,
			Parents:    cedargo.NewEntityUIDSet(parents...),
			Attributes: cedargo.NewRecord(cedargo.RecordMap{"scopes": cedargo.NewSet(scopes...)}),
		},
		resource: {
			UID: resource,
			Attributes: cedargo.NewRecord(cedargo.RecordMap{
				"read_only":   cedargo.Boolean(call.ReadOnly),
				"destructive": cedargo.Boolean(call.Destructive),
				"idempotent":  cedargo.Boolean(call.Idempotent),
			}),
		},
	}
	for uid, e := range d.cfg.Entities {
		if _, ok := entities[uid]; !ok {
			entities[uid] = e
		}
	}
	creq := cedargo.Request{
		Principal: principal,
		Action:    cedargo.NewEntityUID("Action", cedargo.String(call.Call.Name)),
		Resource:  resource,
		Context: cedargo.NewRecord(cedargo.RecordMap{
			"args":    args,
			"session": sessionRecord(req.Session),
			"reach":   reachRecord(req.Reaches),
			"extra":   cedargo.NewRecord(extra),
		}),
	}
	return creq, entities, nil
}

func sessionRecord(f agent.SessionFacts) cedargo.Record {
	seen := make([]cedargo.Value, 0, len(f.Seen))
	for _, s := range f.Seen {
		seen = append(seen, cedargo.NewRecord(cedargo.RecordMap{
			"tool":       cedargo.String(s.Tool),
			"provenance": cedargo.String(s.Provenance),
		}))
	}
	return cedargo.NewRecord(cedargo.RecordMap{
		"saw_untrusted": cedargo.Boolean(f.SawUntrusted()),
		"seen":          cedargo.NewSet(seen...),
		"calls":         countsRecord(f.Calls),
		"started_by":    cedargo.String(f.StartedBy),
		"user_text":     cedargo.String(f.UserText),
		"turn_calls":    countsRecord(f.TurnCalls),
	})
}

func reachRecord(reaches []agent.Reach) cedargo.Record {
	var outside, unknown bool
	items := make([]cedargo.Value, 0, len(reaches))
	for _, r := range reaches {
		outside = outside || r.Where == agent.ReachOutside
		unknown = unknown || r.Where == agent.ReachUnknown
		items = append(items, cedargo.NewRecord(cedargo.RecordMap{
			"kind":   cedargo.String(r.Kind),
			"id":     cedargo.String(r.ID),
			"action": cedargo.String(r.Action),
			"where":  cedargo.String(r.Where),
		}))
	}
	return cedargo.NewRecord(cedargo.RecordMap{
		"outside": cedargo.Boolean(outside),
		"unknown": cedargo.Boolean(unknown),
		"items":   cedargo.NewSet(items...),
	})
}

func countsRecord(counts map[string]int) cedargo.Record {
	m := cedargo.RecordMap{}
	for tool, n := range counts {
		m[cedargo.String(tool)] = cedargo.Long(n)
	}
	return cedargo.NewRecord(m)
}

// argsRecord converts a call's JSON arguments to a Cedar record. No
// arguments give an empty record.
func argsRecord(raw json.RawMessage) (cedargo.Record, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return cedargo.NewRecord(nil), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return cedargo.Record{}, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return cedargo.Record{}, errors.New("trailing data after the arguments")
	}
	switch v := v.(type) {
	case nil:
		return cedargo.NewRecord(nil), nil
	case map[string]any:
		r, err := toValue(v)
		if err != nil {
			return cedargo.Record{}, err
		}
		return r.(cedargo.Record), nil
	}
	return cedargo.Record{}, errors.New("the arguments aren't a JSON object")
}

func toValue(v any) (cedargo.Value, error) {
	switch v := v.(type) {
	case string:
		return cedargo.String(v), nil
	case bool:
		return cedargo.Boolean(v), nil
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return cedargo.Long(n), nil
		}
		f, err := v.Float64()
		if err != nil {
			return nil, err
		}
		return cedargo.NewDecimalFromFloat(f)
	case []any:
		vals := make([]cedargo.Value, 0, len(v))
		for _, e := range v {
			if e == nil {
				continue
			}
			cv, err := toValue(e)
			if err != nil {
				return nil, err
			}
			vals = append(vals, cv)
		}
		return cedargo.NewSet(vals...), nil
	case map[string]any:
		m := cedargo.RecordMap{}
		for k, e := range v {
			if e == nil {
				continue
			}
			cv, err := toValue(e)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			m[cedargo.String(k)] = cv
		}
		return cedargo.NewRecord(m), nil
	}
	return nil, fmt.Errorf("unsupported JSON value %T", v)
}
