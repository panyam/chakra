package host

import (
	"io"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// HostEventKind tags a HostEvent. Each event reports something that happened
// in the host lifecycle. It is not a render instruction. The same stream
// drives a renderer, a tracer, a metrics sink, or a web push.
type HostEventKind string

const (
	// HostRunnerEvent carries one streaming turn event (RunnerEvent). It folds
	// the agent.Event flow (text/thinking/tool deltas) into this stream.
	HostRunnerEvent HostEventKind = "runner-event"
	// HostCommandResult carries a slash-command result (Command).
	HostCommandResult HostEventKind = "command-result"
	// HostTurnDone reports a finished turn (Result).
	HostTurnDone HostEventKind = "turn-done"
	// HostTurnFailed reports a failed turn or a command error (Err).
	HostTurnFailed HostEventKind = "turn-failed"
	// HostTurnCancelled reports a turn that CancelTurn ended (TurnID). Err
	// says what the turn was doing when it stopped. Like a failed turn, its
	// work is rolled back.
	HostTurnCancelled HostEventKind = "turn-cancelled"
	// HostSessionChanged reports the active session id changing (RunID;
	// empty = none).
	HostSessionChanged HostEventKind = "session-changed"
	// HostSessionWarn reports something degraded that did not fail the turn
	// (Err). It covers persistence, a server's tool or event registration,
	// and a model connection that had to resend full history.
	HostSessionWarn HostEventKind = "session-warn"
	// HostTriggerFired reports a turn the user didn't start (TurnID): a
	// trigger's, with the trigger's Label, or one for a message from another
	// session, with the Label "session message".
	HostTriggerFired HostEventKind = "trigger-fired"
	// HostSkillsLoaded reports a server's skills load (ServerID, Loaded,
	// Skipped).
	HostSkillsLoaded HostEventKind = "skills-loaded"
	// HostSkillSkipped reports one skipped skill (ServerID, URI, Err).
	HostSkillSkipped HostEventKind = "skill-skipped"
	// HostEventDropped reports a dropped subscription event (ServerID,
	// EventName).
	HostEventDropped HostEventKind = "event-dropped"
	// HostTaskStatus reports a background task status change (TaskStatus).
	HostTaskStatus HostEventKind = "task-status"
	// HostTaskDetached reports a task detaching to the background (Task).
	HostTaskDetached HostEventKind = "task-detached"
	// HostTaskCompleted reports a background task finishing (Task). It
	// fires after the task.completed event is delivered, so Settle after it
	// waits for the result to reach the next turn's context.
	HostTaskCompleted HostEventKind = "task-completed"
	// HostMessage is a plain informational line (Message).
	HostMessage HostEventKind = "message"
	// HostSubAgentEvent carries a sub-agent's nested turn-lifecycle event
	// (SubAgent). It reports a persona's activity, with scope and depth on the
	// envelope. A surface renders it indented under the parent's turn.
	HostSubAgentEvent HostEventKind = "sub-agent-event"
	// HostServerStateChanged reports an MCP server's connection state changing
	// (ServerID, ServerState, and Err on failed/needs-login). Surfaces use it
	// to degrade gracefully while servers connect asynchronously (see
	// docs/SERVER_STATE.md).
	HostServerStateChanged HostEventKind = "server-state-changed"
	// HostHandoff reports a Team transferring control from one agent to another
	// (From, To). Only Config.Team emits it. The active agent changes, so a
	// surface renders "→ handed off to <To>" and can update which agent is
	// answering.
	HostHandoff HostEventKind = "handoff"
	// HostElicitRequest announces a pending elicitation/approval ask to every
	// surface (AskID, Elicit). The other kinds are fire-and-forget, and this
	// one is answerable. Any surface reads it and calls RespondToAsk(AskID,
	// ...), and the first responder wins. The local terminal UI is one such
	// responder.
	HostElicitRequest HostEventKind = "elicit-request"
	// HostElicitResolved reports that a surface (By) answered a pending ask
	// (AskID), so every other surface retracts its prompt. Action is the
	// answer, and Message is the ask's question. A replay from the RunStore
	// delivers it again with AskID -1, since no prompt waits for it by then.
	// It leaves out what the user typed into a form.
	HostElicitResolved HostEventKind = "elicit-resolved"
	// HostUserInput carries the user's input for a turn as they typed it
	// (Message), before any InputTransform expands it. It is emitted when
	// RunTurn starts, so a surface that joins later, or reloads and replays
	// the log, can show what was asked and not only what was answered.
	HostUserInput HostEventKind = "user-input"
	// HostProcessOutput carries a process's printed output (ProcessOutput).
	// The host reports it as it arrives, not when the model next collects it,
	// so a surface can show a dev server or a build while it runs. It is for
	// the user only. The model's tool results are unchanged, and the RunStore
	// does not keep it.
	HostProcessOutput HostEventKind = "process-output"
	// HostRecord carries a record the app wrote with App.Record, in Record,
	// and the record's turn, if it named one, in TurnID (#682). A replay from
	// the RunStore delivers it again, at the same position with the same
	// Cursor.
	HostRecord HostEventKind = "record"
	// HostSessionMessage reports a message from another session
	// (SessionMessage), when it arrives (#736). The model may read it later.
	// A replay from the RunStore delivers it again.
	HostSessionMessage HostEventKind = "session-message"
	// HostSessionUpdated reports that somebody changed the session outside a
	// turn (#707), such as its model with /provider or its files with /undo.
	// Message says what changed in one line, and Settings is the session's
	// settings after it. By and ClientMessageID are the command's (see
	// DispatchOptions). Commands that only read emit nothing. The RunStore
	// doesn't keep it, since a restart can bring other settings.
	HostSessionUpdated HostEventKind = "session-updated"
)

// ProcessOutput is one stretch of a process's output, from an extension that
// implements ProcessReporter. Successive events for one process arrive in
// order, and the last one has Exited set.
type ProcessOutput struct {
	// Source is the reporting extension's Name. ID is the process id that
	// the extension gives the model (exec_command's session_id). A tool
	// call's result names that id, so a surface can attach the output to the
	// call.
	Source string
	ID     string
	// Command is the command line the process was started with.
	Command string
	// Text is the output since the previous event. A terminal process's
	// output includes its escape sequences.
	Text string
	// TTY says the process runs on a pseudo-terminal, so Text is meant for a
	// terminal: colours, cursor moves, lines a progress bar redraws. Cols and
	// Rows are the terminal's size, so a surface can draw it at that size.
	// Both are zero when TTY is false.
	TTY  bool
	Cols int
	Rows int
	// Dropped counts bytes left out before Text. One event's text is capped,
	// so a longer burst keeps only its end.
	Dropped int64
	// Paused is set once, when the process's streaming budget is spent.
	// Output after that event still reaches the model, but no longer streams.
	// The exit is still reported.
	Paused bool
	// Exited and ExitCode report that the process has finished.
	Exited   bool
	ExitCode int
}

// HostEvent is one domain event that the host announces. It reports
// something that happened. The host fans it out to every Observer,
// fire-and-forget. It is a tagged union, and only the fields named for the
// Kind (in each constant's doc) are set. The host never formats for a
// specific consumer. A renderer turns events into ANSI lines, a tracer into
// spans, a web surface into socket frames.
//
// The host has two other interaction shapes, and events are neither. Input
// arrives INTO the host from a surface, which calls Dispatch/RunTurn when
// the user acts. Mid-turn input REQUESTS use the elicitation seam (an
// AskFunc / ElicitationUI, 1→1 and blocking). Events are the 1→N
// fire-and-forget half, and neither of the others uses this stream.
//
// Every payload survives JSON. A surface in another process decodes a
// HostEvent and renders what an in-process observer does (#5). So a field
// holds a value or a snapshot taken when the event was emitted, never a live
// handle. TestEveryHostEventSurvivesJSON has a sample of every kind, and a
// new kind fails it until it has one too.
type HostEvent struct {
	Kind HostEventKind

	RunnerEvent agent.Event
	Command     CmdResult
	Result      *agent.TurnResult
	Err         string
	Label       string
	Message     string

	// RunID is the session's run when the event was emitted, on every kind.
	// On HostSessionChanged it is the new run, and empty means none. It is
	// empty before the session has a run, so the HostUserInput of a new
	// session's first turn has none. The run is created after that event,
	// and a HostSessionChanged then announces it.
	RunID string

	ServerID    string
	ServerState string // ConnState on HostServerStateChanged

	// ToolSource is the source that serves the call, on a HostRunnerEvent or
	// a HostSubAgentEvent with a ToolCall (#659, #661). It is a server's id, a WithToolSource id, an
	// extension's name, or a built-in source such as "host". So a surface
	// can show "server / tool" without its own lookup. The host resolves it
	// on tool-begin and repeats it on the call's later events. Subscribe's
	// replay from the run store resolves it again, against today's sources.
	// A child's call resolves against the child's own tools: the server
	// tools for a persona, fan-out or team member, the main tools for an
	// extension's child, and the server itself for a server's agent. Empty
	// when the name matches no source, such as a tool the model made up, one
	// whose server has since left the config, or a control tool such as
	// signal_parent or transfer_to_<name>.
	ToolSource string
	URI        string
	EventName  string
	Loaded     int
	Skipped    int

	TaskStatus *core.DetailedTask
	Task       *TaskSnapshot

	// SubAgent is the nested sub-agent event on HostSubAgentEvent.
	SubAgent agent.SubAgentEvent

	// From and To name the agents on HostHandoff (the transfer source and the
	// new active agent).
	From string
	To   string

	// AskID identifies a pending ask on HostElicitRequest / HostElicitResolved,
	// and a surface passes it back to RespondToAsk. Elicit holds the request
	// on HostElicitRequest. By names the resolving surface on
	// HostElicitResolved, the client that sent the message on HostUserInput,
	// and the one that ran the command on HostSessionUpdated. It is a label for people, such as "phone". Any
	// client can send any label, so it grants nothing.
	AskID  int64
	Elicit *core.ElicitationRequest
	By     string
	// Action is accept, decline or cancel on HostElicitResolved, as in MCP.
	// It is empty when the prompt itself failed. Approval says the ask was a
	// yes or no on a call, not another form such as "which branch?".
	Action   string
	Approval bool

	// ProcessOutput is the output on HostProcessOutput.
	ProcessOutput *ProcessOutput

	// TurnID names the turn on HostUserInput, HostTriggerFired, HostTurnDone,
	// HostTurnFailed and HostTurnCancelled. It is the turn's ClientMessageID when the caller
	// gave one, and a generated id otherwise. A steer's HostUserInput has the
	// id of the turn it joined. CancelTurn takes it.
	TurnID string
	// ClientMessageID is the id the client gave the message, on HostUserInput
	// (TurnOptions.ClientMessageID), or the command, on HostSessionUpdated
	// (DispatchOptions.ClientMessageID). A client knows its own by it. Empty
	// when the client gave none.
	ClientMessageID string

	// Record is the app's record on HostRecord.
	Record *agent.Record

	// SessionMessage is the message on HostSessionMessage.
	SessionMessage *SessionMessage

	// Settings are the session's settings on HostSessionUpdated.
	Settings *SessionSettings

	// Cursor is the event's position in the session's event log. Pass it to
	// App.SubscribeFrom to get the events after this one. A persisted event
	// has the same cursor live and when replayed from the RunStore after a
	// restart. The cursor is opaque, so a surface stores it and passes it
	// back without parsing it.
	Cursor string

	// TurnStart is set on the events of a turn, from the turn's first event
	// (usually its HostUserInput) through how it ended. It is the cursor of
	// the stored event before the turn, so SubscribeFrom(TurnStart) replays
	// the whole turn. Say a client resumes in the middle of a turn and needs
	// the turn's text so far. It reads TurnStart off the first event it gets
	// and subscribes again from there. The replay may begin with a few
	// ephemeral events from just before the turn. Events that other
	// goroutines emit while the turn runs, such as a server's state change,
	// get it too. Empty between turns.
	TurnStart string

	// persist asks emit to keep the event in the RunStore too. The spine
	// clears it before the event reaches the log or an observer.
	persist bool

	// callID is the tool call that a HostElicitResolved approval was for. Only
	// the stored answer has it.
	callID string
}

// Observer receives the host's HostEvent stream and does whatever it
// wants with it, such as render to a terminal, emit spans, push to a
// socket, or record for a test. Every event is also recorded on the
// retained event log, and a web surface replays and subscribes onto that
// log. An Observer gets the same stream synchronously and locally. The host
// fans every event out to all registered observers (WithObserver), so a
// renderer and a tracer coexist. On is called from the turn goroutine and
// from event goroutines. An Observer that is not inherently serialized must
// guard its own state.
//
// This is the fire-and-forget half of the host's I/O. It is deliberately
// NOT the input path. A surface drives user input by calling
// Dispatch/RunTurn. Mid-turn, input comes back through the 1→1 blocking
// elicitation seam. Neither of those is an Observer.
//
// On runs while the host holds locks, so it must not call back into the App
// for much. It may call RunID, which takes no lock, and every event already
// has the run id in RunID. It must not call anything that runs a turn or
// swaps the session: RunTurn, RunTurnWith, Submit, Dispatch, AttachRun,
// Resume, Fork, ScopeRuns or Close. Each one waits for the turn
// lock, and a turn may be what is calling On. It must not call anything that
// emits an event either, such as RespondToAsk. The host delivers one event at
// a time, so emitting from On waits on the delivery in progress. An observer
// that needs one of these hands the work to another goroutine.
type Observer interface {
	On(HostEvent)
}

// WithObserver registers an Observer for the host's event stream. Any
// WithObserver suppresses the default terminal renderer, so a TUI or web
// surface takes over rendering. If you also want the terminal output (e.g. a
// renderer plus a tracer), add NewTerminalRenderer(out) explicitly alongside.
// Without any WithObserver, the App renders to the io.Writer passed to
// NewApp.
func WithObserver(o Observer) AppOption {
	return func(opts *appOptions) { opts.observers = append(opts.observers, o) }
}

// NewTerminalRenderer returns the built-in terminal Observer, the ANSI
// line renderer, writing to w. A TUI reuses it by pointing w at a buffer
// and reading the formatted transcript back, rather than reimplementing
// every event's formatting. Color follows the environment (NO_COLOR / TERM);
// use NewTerminalRendererColor to force the decision.
func NewTerminalRenderer(w io.Writer) Observer { return newRenderer(w, envColorEnabled()) }

// NewTerminalRendererColor is NewTerminalRenderer with an explicit color
// decision. A surface uses it after resolving --no-color, or its own
// precedence chain, to suppress the ANSI dim styling to match.
func NewTerminalRendererColor(w io.Writer, colorEnabled bool, opts ...TerminalOption) Observer {
	r := newRenderer(w, colorEnabled)
	for _, o := range opts {
		o(r)
	}
	return r
}

// TerminalOption changes how the terminal renderer draws.
type TerminalOption func(*renderer)

// WithToolResults sets how a tool's result is drawn. draw returns the text for
// it, which may have ANSI styles in it. One line goes behind the tool's name,
// and more lines go under it, indented by ToolResultIndent. draw runs on each
// tool-end event, in order, and must remove control characters that the tool
// sent. Without this option a result is one line, cut to 100 characters.
func WithToolResults(draw func(agent.ToolCall, *core.ToolResult) string) TerminalOption {
	return func(r *renderer) { r.result = draw }
}

// ToolResultIndent is how many columns WithToolResults' lines are indented.
const ToolResultIndent = 4
