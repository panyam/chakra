package host

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// decisionRecord is the Data of a recordDecision. The host stores one for each
// of the main agent's tool calls in a session with a policy (#639).
type decisionRecord struct {
	CallID string    `json:"callId"`
	At     time.Time `json:"at"`
	Source string    `json:"source,omitempty"`
	// Principal is who the session acts for, and ActingAs whose credential
	// the call used.
	Principal string `json:"principal,omitempty"`
	ActingAs  string `json:"actingAs,omitempty"`
	// Decision is empty when something refused the call before the policy saw
	// it.
	Decision   string `json:"decision,omitempty"`
	Policy     string `json:"policy,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Remembered bool   `json:"remembered,omitempty"`
	Error      string `json:"error,omitempty"`
}

// What a policy said about a call, in AuditRecord.Decision.
const (
	DecisionAllow = "allow"
	DecisionAsk   = "ask"
	DecisionDeny  = "deny"
)

// auditedCall is what the auditor knows about a call before the gate sees it.
// The gate decides one call at a time, so the lookups happen out here.
type auditedCall struct {
	source, actingAs string
	// recorded says the gate recorded a decision.
	recorded atomic.Bool
}

type auditedCallKey struct{}

// auditor stores a decisionRecord for every call of the main agent. It is the
// gate's recorder, and its middleware is the outermost one, so it also covers
// a call that something else refused before the gate.
type auditor struct {
	app       *App
	principal func(context.Context) *core.Claims
	actingAs  func(ctx context.Context, sourceID string) string
}

// Record stores the policy's decision. It implements agent.DecisionRecorder.
func (r *auditor) Record(ctx context.Context, rec agent.DecisionRecord) {
	c, ok := ctx.Value(auditedCallKey{}).(*auditedCall)
	if !ok {
		return
	}
	c.recorded.Store(true)
	d := c.record(rec.Request.Call, rec.Request.Principal)
	d.At, d.Policy, d.Reason, d.Remembered, d.Decision = rec.At, rec.Decision.Policy, rec.Decision.Reason, rec.Remembered, DecisionDeny
	switch {
	case rec.Decision.Ask:
		d.Decision = DecisionAsk
	case rec.Decision.Allow:
		d.Decision = DecisionAllow
	}
	if rec.Err != nil {
		d.Error = rec.Err.Error()
	}
	r.app.storeDecision(d)
}

func (r *auditor) wrapToolCall(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
	c := &auditedCall{}
	c.source, _ = r.app.ownerOf(info.Call)
	if r.actingAs != nil && c.source != "" {
		c.actingAs = r.actingAs(ctx, c.source)
	}
	res, err := next(context.WithValue(ctx, auditedCallKey{}, c), info)
	if !c.recorded.Load() {
		var who *core.Claims
		if r.principal != nil {
			who = r.principal(ctx)
		}
		r.app.storeDecision(c.record(info, who))
	}
	return res, err
}

// record returns a record of the call with no decision in it.
func (c *auditedCall) record(info agent.ToolCallInfo, who *core.Claims) decisionRecord {
	return decisionRecord{CallID: info.Call.ID, At: time.Now(), Source: c.source, Principal: core.PrincipalFor(who), ActingAs: c.actingAs}
}

// storeDecision puts d in the run's events. Subscribers don't get it, since it
// is for whoever audits the run.
func (a *App) storeDecision(d decisionRecord) {
	if !a.framing.Load() {
		return
	}
	data, err := json.Marshal(d)
	if err != nil {
		return
	}
	a.events.store(agent.Event{Kind: agent.EventRecord, Record: &agent.Record{Kind: recordDecision, Data: core.NewRawJSON(data)}})
}

type askedCallKey struct{}

// withAskedCall marks ctx with the call an approval is about, so the stored
// answer can say which call it was for.
func withAskedCall(ctx context.Context, info agent.ToolCallInfo) context.Context {
	return context.WithValue(ctx, askedCallKey{}, info.Call.ID)
}

func askedCall(ctx context.Context) string {
	id, _ := ctx.Value(askedCallKey{}).(string)
	return id
}
