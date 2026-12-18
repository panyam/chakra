package agent

import (
	"context"
	"strconv"

	"github.com/panyam/mcpkit/core"
)

// SpanRecorder puts each policy decision on its tool call's span (#563).
// The Runner opens an agent.tool span around every call, and the policy gate
// records from inside it, so core.SpanFromContext finds that span. With no
// TracerProvider, the span is a no-op and so is the record.
//
// The attributes are strings, since core.Span takes only strings:
//
//   - agent.policy.allow: "true" or "false".
//   - agent.policy.name: the policy that denied the call, or "".
//   - agent.policy.reason: the denial's reason.
//   - agent.policy.principal: core.PrincipalFor of the principal.
//   - agent.policy.session: the session facts the decider saw, as
//     SessionFacts.String gives them.
//   - agent.policy.error: the decider's error, set only when it failed.
type SpanRecorder struct{}

// Record sets rec's attributes on the span in ctx.
func (SpanRecorder) Record(ctx context.Context, rec DecisionRecord) {
	span := core.SpanFromContext(ctx)
	span.SetAttribute("agent.policy.allow", strconv.FormatBool(rec.Decision.Allow))
	span.SetAttribute("agent.policy.name", rec.Decision.Policy)
	span.SetAttribute("agent.policy.reason", rec.Decision.Reason)
	span.SetAttribute("agent.policy.principal", core.PrincipalFor(rec.Request.Principal))
	span.SetAttribute("agent.policy.session", rec.Request.Session.String())
	if rec.Err != nil {
		span.SetAttribute("agent.policy.error", rec.Err.Error())
	}
}

// Recorders sends each record to every recorder in it, in order. A nil
// entry is skipped.
type Recorders []DecisionRecorder

// Record passes rec to each recorder.
func (rs Recorders) Record(ctx context.Context, rec DecisionRecord) {
	for _, r := range rs {
		if r != nil {
			r.Record(ctx, rec)
		}
	}
}
