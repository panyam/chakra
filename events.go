package agent

import (
	"github.com/panyam/mcpkit/core"
)

// EventKind discriminates Event payloads. The vocabulary is the surfaces
// contract from docs/DESIGN.md. Every kind is emitted in-process and
// must project 1:1 onto a wire.
type EventKind string

// Event kinds, in the order a typical turn emits them. Thinking markers wrap
// contiguous reasoning deltas within one step. Tool events may interleave
// across parallel calls of the same step. For each call, tool-begin always
// comes before its tool-end, tool-error, tool-denied, or tool-cancelled.
const (
	EventTurnBegin     EventKind = "turn-begin"
	EventThinkingBegin EventKind = "thinking-begin"
	EventThinkingDelta EventKind = "thinking-delta"
	EventThinkingEnd   EventKind = "thinking-end"
	EventTextDelta     EventKind = "text-delta"
	// EventTextWithdrawn marks that a ReplyCheck stopped the step's reply
	// (#24). When Text is empty, what the step's text-delta events sent is no
	// longer part of the conversation, so a surface removes it or marks it
	// withdrawn. Under HoldSentence the sentences already sent stay. Text then
	// holds them, and a surface leaves them alone (#629).
	// The Runner sends it too when a reply went silent or broke off and it asks
	// the model again (ErrReplySilent, #796, and ErrReplyCut, #806). The next deltas then belong to the same
	// step, with a new MessageID, and no EventStep comes between.
	// MessageID is the id those events had. Reason is the verdict's Retry or
	// Stop text. It comes before the step's EventStep, and it is sent even
	// when the check refused the first piece and no text went out.
	EventTextWithdrawn EventKind = "text-withdrawn"
	EventToolBegin     EventKind = "tool-begin"
	EventToolEnd       EventKind = "tool-end"
	EventToolError     EventKind = "tool-error"
	EventToolDenied    EventKind = "tool-denied"
	// EventToolCancelled marks a call that the user cancelled mid-flight
	// through a TurnRequest Control. The tool did not fail, because the user
	// stopped it. So this kind is separate from tool-error, and surfaces can
	// render an interrupt differently from a failure. Reason holds the
	// model-visible feedback text.
	EventToolCancelled EventKind = "tool-cancelled"
	// EventToolUnavailable marks a call to a tool whose backing server was
	// not reachable (ErrNotAvailableNow). The tool exists, but its server is
	// down right now. Nothing failed on the server, because the server just
	// isn't there yet. So this kind is separate from tool-error. A surface can
	// render it as a transient miss, and evals keyed on Error don't count it.
	// Reason holds the model-visible feedback text. The turn continues, so
	// the model can retry, route around it, or tell the user. See
	// docs/SERVER_STATE.md.
	EventToolUnavailable EventKind = "tool-unavailable"
	// EventCompaction marks that a Compactor rewrote the turn's working
	// messages before a model call. It summarized the head and kept a recent
	// tail verbatim. Step says which call, and a Step above 1 is a mid-turn
	// compaction. It is emitted only when compaction actually fired.
	// Compaction holds the before/after message counts. Surfaces can render
	// a "compacted context" note, and evals can assert that it happened.
	EventCompaction EventKind = "compaction"
	// EventSignal marks that a child agent raised an upward Signal. The
	// parent Runner observes it at the dispatch join (issue 1165). Signal
	// holds the raised signal. This event projects the control-axis "up"
	// channel for observability, and a surface renders "child escalated".
	// The SignalPolicy decides the signal's effect on the turn, inject or
	// abort. This event does not.
	EventSignal EventKind = "signal"
	// EventTurnContinued marks that a TurnEndHook refused the model's final
	// answer (#150). Step is the step that answered. Reason is the message
	// that the turn continues with. That message also joins the record as a
	// RoleSystem note, or as RoleUser when the verdict set AsUser. A Stop
	// emits no turn-continued, and the turn ends with EventError. Another
	// step follows unless the turn is at MaxSteps.
	EventTurnContinued EventKind = "turn-continued"
	// EventStuck marks that NewStuckDetector found the turn repeating itself
	// before a model call (#278). Stuck says what repeated. The policy acts
	// on that same call, so the event comes before the call's EventStep.
	EventStuck EventKind = "stuck"
	// EventRetrieved marks that NewRetrievalStage gathered context before
	// the turn's first model call (#280). Retrieval lists what went in, what
	// the budget dropped and which retrievers failed.
	EventRetrieved EventKind = "retrieved"
	// EventRefusalFree marks a step that cost no step (#281). Every tool call
	// in it was refused free or answered with a FreeResult (#316), or a
	// turn-end hook continued with Free. Step is the model call, and Reason
	// says why it was free. The refused calls still emit EventToolDenied, a
	// free result still emits EventToolEnd, and a free Continue still emits
	// EventTurnContinued.
	EventRefusalFree EventKind = "refusal-free"
	// EventPlan sends the plan that a model published with update_plan
	// (#148). Plan holds the whole plan each time, so a surface replaces the
	// plan it showed. Step is the step whose tool call published it.
	EventPlan EventKind = "plan"
	// EventSlot sends a slot's whole value after a write (#279). A run's
	// event log keeps every write, so Slots.RestoreSlots rebuilds the slots
	// for a resumed run. Step is the step whose tool call wrote it.
	EventSlot EventKind = "slot"
	// EventStep closes one model call. Step is the call. Model is the name a
	// StepStage gave it through StepView.ProviderName (#185), and it is empty
	// when no stage named the step. Usage holds what the provider reported for
	// the call, or nil when it reported none. For a reply that a ReplyCheck
	// stopped, it is an estimate unless the provider had already reported. It fires after the call's deltas
	// and before its tool calls run. Every step emits one, so a watcher can
	// sum the usage of a turn that is killed before EventTurnEnd (#262). The
	// sum leaves out a structured or guided finalize call, which TurnResult
	// counts. Surfaces show a line only for a named step.
	EventStep    EventKind = "step"
	EventTurnEnd EventKind = "turn-end"
	EventError   EventKind = "error"
	// EventRecord holds a record that the code around the Runner wrote into a
	// run's event log, in Record. The Runner never emits it. A host writes
	// one to keep its own entries in order with the runner's, such as the
	// user's input that started a turn, or an app's receipt for a message
	// (#681, #682). A surface skips a record whose kind it doesn't know.
	EventRecord EventKind = "record"
)

// Event is one increment of a running turn, and surfaces consume it.
// Constraint A2 makes it JSON-tagged, with a stable kind and no Go-only
// fields. Events have no turn or session identity on purpose. In-process,
// the emit closure is scoped to one Run call. Wire layers wrap events in
// their own envelope with a session id, turn id and sequence. The one id an
// event has is MessageID, and only when the caller gave the turn a
// TurnRequest.TurnID.
type Event struct {
	Kind EventKind `json:"kind"`

	// Step is the 1-based loop step for step-scoped kinds (deltas, tool
	// events). Zero on turn-begin, turn-end, and error.
	Step int `json:"step,omitempty"`

	// Text holds the fragment for text-delta and thinking-delta, and what is
	// left of a stopped reply for text-withdrawn.
	Text string `json:"text,omitempty"`

	// ToolCall identifies the call for tool-begin, tool-end, and
	// tool-error.
	ToolCall *ToolCall `json:"toolCall,omitempty"`

	// ToolResult is the outcome on tool-end, including IsError results.
	// tool-error is reserved for dispatch failures.
	ToolResult *core.ToolResult `json:"toolResult,omitempty"`

	// Error is the failure description on tool-error and error. A string,
	// not an error value, so the event crosses wires unchanged.
	Error string `json:"error,omitempty"`

	// Reason is the human-readable justification on four kinds. On
	// tool-denied it says why the approval policy refused the call. On
	// tool-cancelled it says the user stopped the call. On turn-continued it
	// is the message that a TurnEndHook refused the answer with. On
	// text-withdrawn it says why the reply was stopped. All four
	// are outcomes of a decision, not failures, so Reason is
	// separate from Error. None of them has a ToolResult.
	Reason string `json:"reason,omitempty"`

	// Result is the completed turn on turn-end.
	Result *TurnResult `json:"result,omitempty"`

	// Compaction holds the before/after message counts on compaction.
	Compaction *CompactionInfo `json:"compaction,omitempty"`

	// Signal is the upward signal a child raised, on EventSignal.
	Signal *Signal `json:"signal,omitempty"`

	// Plan is the model's whole current plan, on EventPlan.
	Plan *Plan `json:"plan,omitempty"`

	// Slot is a slot's name and new value, on EventSlot.
	Slot *SlotUpdate `json:"slot,omitempty"`

	// Stuck says what repeated, on EventStuck.
	Stuck *StuckFinding `json:"stuck,omitempty"`

	// Retrieval says what a retrieval stage injected, on EventRetrieved.
	Retrieval *RetrievalInfo `json:"retrieval,omitempty"`

	// Model names the provider that answered, on EventStep. See
	// StepView.ProviderName.
	Model string `json:"model,omitempty"`

	// Usage is one model call's token counts, on EventStep.
	Usage *Usage `json:"usage,omitempty"`

	// Record is the record on EventRecord.
	Record *Record `json:"record,omitempty"`

	// MessageID is the ID of the message the event belongs to, when the turn
	// has a TurnRequest.TurnID. The thinking and text events of a step and
	// its EventStep have the assistant message's id. Every tool event of a
	// call has the id of the call's result message. EventTurnContinued has
	// the continuation's id, and EventSignal the signal note's. A surface
	// keys what it streams by this id, and the stored message has the same
	// one.
	MessageID string `json:"messageId,omitempty"`
}

// Record is one entry that the code around the Runner wrote into a run's
// event log (EventRecord). Kind names what the record is, and the writer
// chooses it. chakra interprets no kind, except that the host reserves kinds
// that start with "chakra." for its own entries. Data is the writer's
// payload, and it may be empty. TurnID names the turn the record belongs to,
// and it is empty for a record written between turns.
type Record struct {
	Kind   string       `json:"kind"`
	Data   core.RawJSON `json:"data,omitzero"`
	TurnID string       `json:"turnId,omitempty"`
}

// CompactionInfo reports the message count before and after a compaction
// pass summarized the head. After < Before whenever the event fires.
type CompactionInfo struct {
	Before int `json:"before"`
	After  int `json:"after"`
}
