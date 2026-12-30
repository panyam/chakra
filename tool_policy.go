package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/panyam/mcpkit/core"
)

// PolicyDecider decides whether one tool call may run, against a written
// policy (#541).
//
// Say an agent reads a customer's email, then gets asked to issue a refund.
// Each call alone looks allowed. A policy such as "no payment may follow
// outside content in the same session" needs to know what the session has
// already seen. So a decider gets the call, who it acts for, and a summary of
// the session, and the policy gate denies the call when the decider says no.
//
// The interface doesn't assume an engine. A plain Go function implements it
// through PolicyDeciderFunc, and so can Cedar or OPA in a satellite module.
type PolicyDecider interface {
	// Decide returns the decision for req. An error denies the call, since a
	// policy that can't be evaluated can't allow anything.
	Decide(ctx context.Context, req PolicyRequest) (PolicyDecision, error)
}

// PolicyDeciderFunc adapts a function to PolicyDecider.
type PolicyDeciderFunc func(ctx context.Context, req PolicyRequest) (PolicyDecision, error)

// Decide calls f.
func (f PolicyDeciderFunc) Decide(ctx context.Context, req PolicyRequest) (PolicyDecision, error) {
	return f(ctx, req)
}

// PolicyRequest is what a PolicyDecider sees for one call.
type PolicyRequest struct {
	// Call is the call as the gate received it, with its tool annotations
	// and its place in the run. Middleware before the gate may have
	// rewritten its arguments.
	Call ToolCallInfo

	// Principal is who the run acts for, as an authenticated identity. It is
	// nil when the host has none, such as agentchat run locally. A host
	// behind mcpkit's ext/auth or oneauth gets it from its validator, and
	// core.PrincipalFor gives its string form.
	Principal *core.Claims

	// Session summarises what the session did before this call.
	Session SessionFacts

	// Reaches is what the call touches, as PolicyGateConfig.Reach reported
	// it. It is empty for a tool that reports nothing.
	Reaches []Reach
}

// NotGiven returns the entries of Reaches that the session wasn't given, or
// that the tool can't tell about.
func (r PolicyRequest) NotGiven() []Reach {
	var out []Reach
	for _, reach := range r.Reaches {
		if reach.Where != ReachInside {
			out = append(out, reach)
		}
	}
	return out
}

// SessionFacts is what a policy can know about the session before a call.
// The gate builds it from calls that ran, so a call some middleware refused
// leaves no trace here.
type SessionFacts struct {
	// Seen lists the content in context that the operator hasn't vouched
	// for, one entry per tool and label, in the order each first returned
	// some. It uses Taint's labels, so it is empty until a call labelled
	// ProvenanceWorld or ProvenanceAgent has run.
	Seen []ContentSource

	// Calls counts each tool's calls that ran this session, or are running,
	// keyed by tool name. A denied call doesn't count, and neither does one
	// that returned an error.
	Calls map[string]int

	// StartedBy is who started this turn. It is empty until the gate's
	// TurnStart hook has run.
	StartedBy TurnStarter

	// UserText is the user's message that started this turn. A rule such as
	// "change a booking only after the user says yes" reads it (#568). It is
	// empty when something else started the turn, so an old yes can't cover
	// a new change (#737). It is also empty until the gate's TurnStart hook
	// has run.
	UserText string

	// TurnCalls counts each tool's calls this turn, the way Calls does
	// for the whole session. So "one yes covers one change" checks that
	// TurnCalls has no change yet.
	TurnCalls map[string]int
}

// SawUntrusted reports whether any content the operator hasn't vouched for
// is in context.
func (f SessionFacts) SawUntrusted() bool { return len(f.Seen) > 0 }

// ContentSource names one tool whose output is in context, and its label.
type ContentSource struct {
	Tool       string     `json:"tool"`
	Provenance Provenance `json:"provenance"`
}

// PolicyDecision is a decider's answer for one call.
type PolicyDecision struct {
	// Allow lets the call run. False denies it, unless Ask is set.
	Allow bool

	// Ask puts the call to the user, and the user's answer decides. It wins
	// over Allow. PolicyGateConfig.Approval does the asking, and with none
	// the call is denied. The user reads Reason in the question, so it
	// should say what the call reaches.
	Ask bool

	// Policy identifies the rule that decided, such as a Cedar policy ID. It
	// may be empty for an allow that no rule matched.
	Policy string

	// Reason explains the decision in a sentence. For a denial the model
	// reads it, so it should say what was refused and why, in terms the
	// model can act on.
	Reason string
}

// DecisionRecord is one decision as the gate records it.
type DecisionRecord struct {
	// At is when the gate decided.
	At time.Time

	// Request is what the decider saw.
	Request PolicyRequest

	// Decision is what it returned. When Err is set, the gate denied the
	// call and Decision describes that denial.
	Decision PolicyDecision

	// Remembered says that Decision asks, and the user had already approved
	// this for the session. Nobody was asked again.
	Remembered bool

	// Err is the decider's error, if it failed.
	Err error
}

// DecisionRecorder receives one record per tool call the policy gate sees,
// allowed calls included, so an operator can see why each call ran or
// didn't. Record runs on the call's goroutine, before the call runs, so it
// should not block for long.
type DecisionRecorder interface {
	Record(ctx context.Context, rec DecisionRecord)
}

// SlogRecorder logs each decision through slog: an allow or an ask at Info, and
// a denial at Warn. Each line has the tool, the decision, the policy, the
// reason, the principal, and the session facts the decider saw.
type SlogRecorder struct {
	// Logger receives the lines. Nil uses slog.Default().
	Logger *slog.Logger
}

// Record logs rec.
func (r SlogRecorder) Record(ctx context.Context, rec DecisionRecord) {
	l := r.Logger
	if l == nil {
		l = slog.Default()
	}
	level, msg := slog.LevelInfo, "tool call allowed"
	switch {
	case rec.Remembered:
		msg = "tool call allowed, approved earlier for the session"
	case rec.Decision.Ask:
		msg = "tool call needs the user's approval"
	case !rec.Decision.Allow:
		level, msg = slog.LevelWarn, "tool call denied"
	}
	attrs := []slog.Attr{
		slog.String("tool", rec.Request.Call.Call.Name),
		slog.String("call_id", rec.Request.Call.Call.ID),
		slog.String("policy", rec.Decision.Policy),
		slog.String("reason", rec.Decision.Reason),
		slog.String("principal", core.PrincipalFor(rec.Request.Principal)),
		slog.String("session", rec.Request.Session.String()),
	}
	if out := rec.Request.NotGiven(); len(out) > 0 {
		attrs = append(attrs, slog.Any("not_given", out))
	}
	if rec.Err != nil {
		attrs = append(attrs, slog.String("error", rec.Err.Error()))
	}
	l.LogAttrs(ctx, level, msg, attrs...)
}
