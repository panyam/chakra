package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Record kinds the host writes into a run's event log for the events that
// frame a turn (#681). A replay turns each back into the host event it came
// from. The "chakra." prefix is reserved for the host (agent.Record).
const (
	recordUserInput     = "chakra.user-input"
	recordTriggerFired  = "chakra.trigger-fired"
	recordTurnDone      = "chakra.turn-done"
	recordTurnFailed    = "chakra.turn-failed"
	recordTurnCancelled = "chakra.turn-cancelled"
	// recordSessionMessage holds a sessionMessageRecord.
	recordSessionMessage = "chakra.session-message"
	// recordAnswer holds an answerRecord.
	recordAnswer = "chakra.answer"
	// recordDecision holds a decisionRecord. Only AuditRecords reads it, so a
	// replay skips it.
	recordDecision = "chakra.decision"
)

// ErrReservedRecordKind is App.Record's answer to a record whose kind is
// empty or starts with "chakra.", the prefix the host keeps for its own
// records.
var ErrReservedRecordKind = errors.New(`host: a record's kind must be non-empty and not start with "chakra."`)

// Record appends an app-defined record to the session's event log, in order
// with the agent's events, and returns its cursor. Say a server accepts a
// user's message, or its input policy refuses one, or it sends a fixed reply
// without a model call. Record keeps that entry in the session's log, where
// every Subscribe and SubscribeFrom reader gets it as a HostRecord, and a
// replay after a restart gets it at the same position with the same cursor.
// LoadRun returns it as an agent.EventRecord among the run's events.
//
// The kind is the app's namespace, and chakra doesn't interpret it. A record
// may name the turn it belongs to in TurnID. Data may be empty.
//
// With a RunStore, Record writes the record before it returns, together
// with any of the running turn's events still waiting. Before the session's
// first run exists, the record waits for the run that the next turn
// creates. A failed write returns its error with the cursor, and the record
// stays queued for the next write. Without a RunStore the record is live
// only, like the session itself. Record may be called while a turn runs,
// from any goroutine, but not from an Observer's On.
func (a *App) Record(ctx context.Context, r agent.Record) (string, error) {
	if r.Kind == "" || strings.HasPrefix(r.Kind, "chakra.") {
		return "", ErrReservedRecordKind
	}
	off := a.emit(HostEvent{Kind: HostRecord, Record: &r, TurnID: r.TurnID, persist: a.session.store != nil})
	ev, _ := a.events.log.ReadAt(off)
	cur := ev.Cursor
	if err := a.events.flush(ctx, a.session.store, a.session.currentRunID); err != nil {
		return cur, err
	}
	return cur, nil
}

// framingRecord is the Data of a framing record. Each field is set for the
// kinds its HostEvent field is set for.
type framingRecord struct {
	Message         string `json:"message,omitempty"`
	Label           string `json:"label,omitempty"`
	ClientMessageID string `json:"clientMessageId,omitempty"`
	Err             string `json:"err,omitempty"`
	By              string `json:"by,omitempty"`
}

// answerRecord is the Data of a HostElicitResolved in the store. The user's
// form values are not in it. The tool call has what it needed of them.
type answerRecord struct {
	Question string `json:"question"`
	Action   string `json:"action"`
	By       string `json:"by,omitempty"`
	Approval bool   `json:"approval,omitempty"`
	// CallID is the tool call an approval was for.
	CallID string `json:"callId,omitempty"`
}

func answerEvent(ev HostEvent) (agent.Event, bool) {
	data, err := json.Marshal(answerRecord{Question: ev.Message, Action: ev.Action, By: ev.By, Approval: ev.Approval, CallID: ev.callID})
	if err != nil {
		return agent.Event{}, false
	}
	return agent.Event{Kind: agent.EventRecord, Record: &agent.Record{Kind: recordAnswer, Data: core.NewRawJSON(data)}}, true
}

// framingKinds maps each host event kind that frames a turn to its record
// kind.
var framingKinds = map[HostEventKind]string{
	HostUserInput:     recordUserInput,
	HostTriggerFired:  recordTriggerFired,
	HostTurnDone:      recordTurnDone,
	HostTurnFailed:    recordTurnFailed,
	HostTurnCancelled: recordTurnCancelled,
}

// isFraming reports whether k frames a turn, so a persisted turn keeps it.
func isFraming(k HostEventKind) bool {
	_, ok := framingKinds[k]
	return ok
}

// closesTurn reports whether stored event e is the record a turn ends with.
func closesTurn(e agent.Event) bool {
	if e.Kind != agent.EventRecord || e.Record == nil {
		return false
	}
	switch e.Record.Kind {
	case recordTurnDone, recordTurnFailed, recordTurnCancelled:
		return true
	}
	return false
}

// framingEvent is the stored record for a host event that frames a turn. A
// turn-done record leaves out the TurnResult, because the turn's runner
// turn-end event already holds it.
func framingEvent(ev HostEvent) (agent.Event, bool) {
	kind, ok := framingKinds[ev.Kind]
	if !ok {
		return agent.Event{}, false
	}
	data, err := json.Marshal(framingRecord{Message: ev.Message, Label: ev.Label, ClientMessageID: ev.ClientMessageID, Err: ev.Err, By: ev.By})
	if err != nil {
		return agent.Event{}, false
	}
	return agent.Event{Kind: agent.EventRecord, Record: &agent.Record{Kind: kind, Data: core.NewRawJSON(data), TurnID: ev.TurnID}}, true
}

// replayer turns a run's stored events back into the host events a live
// subscriber saw. It is stateful because a turn-done record gets the result
// of the runner turn-end event before it.
type replayer struct {
	lastResult *agent.TurnResult
	// turnStart is the TurnStart of the turn being replayed, and empty
	// between turns.
	turnStart string
}

// at returns the host event for stored event seq of run, with its TurnStart,
// and false for a record it doesn't know. A turn opens at its user-input or
// trigger-fired record, or at its runner turn-begin when it has none, as a turn that runs
// a late steer does. That matches the TurnStart the live event had, because
// the stored event before the turn is the same either way.
func (r *replayer) at(run string, seq int, e agent.Event) (HostEvent, bool) {
	opens := r.turnStart == "" && (e.Kind == agent.EventTurnBegin ||
		e.Kind == agent.EventRecord && e.Record != nil && (e.Record.Kind == recordUserInput || e.Record.Kind == recordTriggerFired))
	if opens {
		r.turnStart = cursor{run: run, seq: seq - 1}.String()
	}
	ev, ok := r.next(e)
	ev.TurnStart = r.turnStart
	if ok && (ev.Kind == HostTurnDone || ev.Kind == HostTurnFailed || ev.Kind == HostTurnCancelled) {
		r.turnStart = ""
	}
	return ev, ok
}

// next returns the host event for one stored event, and false for a record
// it doesn't know.
func (r *replayer) next(e agent.Event) (HostEvent, bool) {
	if e.Kind != agent.EventRecord {
		if e.Kind == agent.EventTurnEnd {
			r.lastResult = e.Result
		}
		return HostEvent{Kind: HostRunnerEvent, RunnerEvent: e}, true
	}
	if e.Record == nil {
		return HostEvent{}, false
	}
	if !strings.HasPrefix(e.Record.Kind, "chakra.") {
		rec := *e.Record
		return HostEvent{Kind: HostRecord, Record: &rec, TurnID: rec.TurnID}, true
	}
	if e.Record.Kind == recordSessionMessage {
		var r sessionMessageRecord
		if json.Unmarshal(e.Record.Data.Raw(), &r) != nil {
			return HostEvent{}, false
		}
		return HostEvent{Kind: HostSessionMessage, SessionMessage: &r.Message}, true
	}
	if e.Record.Kind == recordAnswer {
		var r answerRecord
		if json.Unmarshal(e.Record.Data.Raw(), &r) != nil {
			return HostEvent{}, false
		}
		return HostEvent{Kind: HostElicitResolved, AskID: -1, By: r.By, Action: r.Action, Approval: r.Approval, Message: r.Question}, true
	}
	var kind HostEventKind
	for k, rk := range framingKinds {
		if rk == e.Record.Kind {
			kind = k
		}
	}
	if kind == "" {
		return HostEvent{}, false
	}
	var d framingRecord
	if raw := e.Record.Data.Raw(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &d); err != nil {
			return HostEvent{}, false
		}
	}
	ev := HostEvent{Kind: kind, TurnID: e.Record.TurnID, Message: d.Message, Label: d.Label, ClientMessageID: d.ClientMessageID, Err: d.Err, By: d.By}
	if kind == HostTurnDone {
		ev.Result = r.lastResult
	}
	return ev, true
}
