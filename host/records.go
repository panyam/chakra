package host

import (
	"encoding/json"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Record kinds the host writes into a run's event log for the events that
// frame a turn (#681). A replay turns each back into the host event it came
// from. The "chakra." prefix is reserved for the host (agent.Record).
const (
	recordUserInput     = "chakra.user-input"
	recordTurnDone      = "chakra.turn-done"
	recordTurnFailed    = "chakra.turn-failed"
	recordTurnCancelled = "chakra.turn-cancelled"
)

// framingRecord is the Data of a framing record. Each field is set for the
// kinds its HostEvent field is set for.
type framingRecord struct {
	Message         string `json:"message,omitempty"`
	Label           string `json:"label,omitempty"`
	ClientMessageID string `json:"clientMessageId,omitempty"`
	Err             string `json:"err,omitempty"`
}

// framingKinds maps each host event kind that frames a turn to its record
// kind.
var framingKinds = map[HostEventKind]string{
	HostUserInput:     recordUserInput,
	HostTurnDone:      recordTurnDone,
	HostTurnFailed:    recordTurnFailed,
	HostTurnCancelled: recordTurnCancelled,
}

// isFraming reports whether k frames a turn, so a persisted turn keeps it.
func isFraming(k HostEventKind) bool {
	_, ok := framingKinds[k]
	return ok
}

// framingEvent is the stored record for a host event that frames a turn. A
// turn-done record leaves out the TurnResult, because the turn's runner
// turn-end event already holds it.
func framingEvent(ev HostEvent) (agent.Event, bool) {
	kind, ok := framingKinds[ev.Kind]
	if !ok {
		return agent.Event{}, false
	}
	data, err := json.Marshal(framingRecord{Message: ev.Message, Label: ev.Label, ClientMessageID: ev.ClientMessageID, Err: ev.Err})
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
// and false for a record it doesn't know. A turn opens at its user-input
// record, or at its runner turn-begin when it has none, as a turn that runs
// a late steer does. That matches the TurnStart the live event had, because
// the stored event before the turn is the same either way.
func (r *replayer) at(run string, seq int, e agent.Event) (HostEvent, bool) {
	opens := r.turnStart == "" && (e.Kind == agent.EventTurnBegin ||
		e.Kind == agent.EventRecord && e.Record != nil && e.Record.Kind == recordUserInput)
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
	ev := HostEvent{Kind: kind, TurnID: e.Record.TurnID, Message: d.Message, Label: d.Label, ClientMessageID: d.ClientMessageID, Err: d.Err}
	if kind == HostTurnDone {
		ev.Result = r.lastResult
	}
	return ev, true
}
