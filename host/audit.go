package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// AuditRecord is one tool call as an auditor reads it: who asked, whose
// credential it used, what the policy and the user said, and what happened.
//
// Principal, ActingAs, Source, Decision, Policy and Reason come from the
// policy (WithPolicy). They are empty for a session without one, and for a
// run stored before the host recorded decisions.
type AuditRecord struct {
	RunID  string `json:"runId"`
	TurnID string `json:"turnId,omitempty"`
	CallID string `json:"callId"`

	// At is when the policy decided.
	At time.Time `json:"at,omitzero"`

	// Tool and Args are the call as the model made it. Args may hold what a
	// user typed, such as an email's text, so treat an export as you treat
	// the conversation. Source is the id of the server or tool source that
	// has the tool.
	Tool   string       `json:"tool"`
	Args   core.RawJSON `json:"args,omitzero"`
	Source string       `json:"source,omitempty"`

	// Principal is who the session acts for. ActingAs is who made the call:
	// the agent when it acts for Principal with a token of its own, or
	// whoever's credential it used (PolicyConfig.ActingAs).
	Principal string `json:"principal,omitempty"`
	ActingAs  string `json:"actingAs,omitempty"`

	// Decision is DecisionAllow, DecisionAsk or DecisionDeny. It is empty
	// when no policy saw the call. Remembered says an ask was already
	// approved for the session, so nobody was asked again. PolicyError is why
	// the policy couldn't be checked.
	Decision    string `json:"decision,omitempty"`
	Policy      string `json:"policy,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Remembered  bool   `json:"remembered,omitempty"`
	PolicyError string `json:"policyError,omitempty"`

	// Answer is the user's accept, decline or cancel when the call was put to
	// them, and AnsweredBy is the label of the client they answered from.
	Answer     string `json:"answer,omitempty"`
	AnsweredBy string `json:"answeredBy,omitempty"`

	// Outcome is one of the Outcome constants. Detail says why a call didn't
	// succeed.
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

// How a call ended, in AuditRecord.Outcome.
const (
	// OutcomeOK is a call that returned a result.
	OutcomeOK = "ok"
	// OutcomeToolError is a result that the tool marked as an error.
	OutcomeToolError = "tool_error"
	// OutcomeFailed is a call that never got a result, such as one to a tool
	// that doesn't exist.
	OutcomeFailed = "failed"
	// OutcomeDenied is a call that the policy, the user or a middleware
	// refused.
	OutcomeDenied = "denied"
	// OutcomeCancelled is a call the user stopped.
	OutcomeCancelled = "cancelled"
	// OutcomeUnavailable is a call to a server that couldn't be reached.
	OutcomeUnavailable = "unavailable"
	// OutcomeUnfinished is a call with no ending in the run. The turn was
	// cancelled, or the process died. The tool may have done its work.
	OutcomeUnfinished = "unfinished"
)

// AuditRecords returns one record per tool call of a stored run, in the order
// the calls began. It reads the run from st and needs no App, so it works on a
// run from another process. An unknown run is an error.
//
// A sub-agent's own calls aren't in the run's events, so only the call that
// started the sub-agent is here.
func AuditRecords(ctx context.Context, st agent.RunStore, runID string) ([]AuditRecord, error) {
	b := auditBuilder{runID: runID}
	for after := 0; ; {
		page, err := agent.ListRunEvents(ctx, st, agent.ListRunEventsRequest{RunID: runID, After: after, KeepBlobs: true})
		if err != nil {
			return nil, fmt.Errorf("host: audit of run %q: %w", runID, err)
		}
		if !page.Found {
			return nil, fmt.Errorf("host: audit: no run %q in the store", runID)
		}
		for _, e := range page.Events {
			b.add(e)
		}
		if !page.More {
			return b.records, nil
		}
		after = page.Next
	}
}

// ExportAudit writes AuditRecords to w as JSON lines, one record per line.
func ExportAudit(ctx context.Context, st agent.RunStore, runID string, w io.Writer) error {
	recs, err := AuditRecords(ctx, st, runID)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	for _, r := range recs {
		if err := enc.Encode(r); err != nil {
			return fmt.Errorf("host: audit of run %q: %w", runID, err)
		}
	}
	return nil
}

// auditBuilder turns a run's events into records.
type auditBuilder struct {
	runID   string
	turnID  string
	records []AuditRecord
	// open holds the indexes of the records with no ending yet. Some
	// providers use the same call ids in every turn, so an id alone doesn't
	// find a record.
	open []int
}

// find returns the oldest open record for a call, or nil.
func (b *auditBuilder) find(callID string) *AuditRecord {
	for _, i := range b.open {
		if b.records[i].CallID == callID {
			return &b.records[i]
		}
	}
	return nil
}

func (b *auditBuilder) end(e agent.Event, outcome, detail string) {
	if e.ToolCall == nil {
		return
	}
	for n, i := range b.open {
		if r := &b.records[i]; r.CallID == e.ToolCall.ID {
			r.Outcome, r.Detail = outcome, detail
			b.open = slices.Delete(b.open, n, n+1)
			return
		}
	}
}

func (b *auditBuilder) add(e agent.Event) {
	switch e.Kind {
	case agent.EventTurnBegin:
		b.open = nil
	case agent.EventToolBegin:
		if e.ToolCall == nil {
			return
		}
		b.open = append(b.open, len(b.records))
		b.records = append(b.records, AuditRecord{
			RunID: b.runID, TurnID: b.turnID, CallID: e.ToolCall.ID, Tool: e.ToolCall.Name, Args: e.ToolCall.Args, Outcome: OutcomeUnfinished,
		})
	case agent.EventToolEnd:
		if e.ToolResult != nil && e.ToolResult.IsError {
			b.end(e, OutcomeToolError, resultText(e.ToolResult))
			return
		}
		b.end(e, OutcomeOK, "")
	case agent.EventToolError:
		b.end(e, OutcomeFailed, e.Error)
	case agent.EventToolDenied:
		b.end(e, OutcomeDenied, e.Reason)
	case agent.EventToolCancelled:
		b.end(e, OutcomeCancelled, e.Reason)
	case agent.EventToolUnavailable:
		b.end(e, OutcomeUnavailable, e.Reason)
	case agent.EventRecord:
		if e.Record != nil {
			b.addRecord(*e.Record)
		}
	}
}

func (b *auditBuilder) addRecord(rec agent.Record) {
	switch rec.Kind {
	case recordUserInput, recordTriggerFired:
		b.turnID = rec.TurnID
	case recordDecision:
		var d decisionRecord
		if json.Unmarshal(rec.Data.Raw(), &d) != nil {
			return
		}
		if r := b.find(d.CallID); r != nil {
			r.At, r.Source, r.Principal, r.ActingAs = d.At, d.Source, d.Principal, d.ActingAs
			r.Decision, r.Policy, r.Reason, r.Remembered, r.PolicyError = d.Decision, d.Policy, d.Reason, d.Remembered, d.Error
		}
	case recordAnswer:
		var a answerRecord
		if json.Unmarshal(rec.Data.Raw(), &a) != nil || a.CallID == "" {
			return
		}
		if r := b.find(a.CallID); r != nil {
			r.Answer, r.AnsweredBy = a.Action, a.By
		}
	}
}
