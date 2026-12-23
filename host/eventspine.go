package host

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/panyam/chakra"
	gocurrent "github.com/panyam/gocurrent"
)

// eventSpine is the per-session event backbone: the retained log every surface
// reads from, the synchronous local observers, the events waiting for the
// RunStore, and the offset marking how much of the log the RunStore already
// holds.
//
// The four belong together because replay is stitched from two sources that
// must agree. log covers [persisted, len) in memory, and the RunStore covers
// [0, persisted). A two-step read of them would race, and could replay an
// event twice or skip one. Subscribe reads them as a consistent pair under
// persistMu, and flush advances them together under the same lock.
//
// The Queue itself is reachable as log rather than wrapped in delegating
// methods. Its barrier semantics (Resolve, AwaitResolution) implement the
// multi-surface ask protocol. Hiding them behind pass-throughs would obscure
// the contract that callers actually reason about.
type eventSpine struct {
	log *gocurrent.Queue[HostEvent]

	// mu serializes local delivery only. The async server connections, the
	// turn goroutine, and the event goroutines all emit, and the terminal
	// renderer is not concurrency-safe.
	mu        sync.Mutex
	observers []Observer

	// appendMu makes appending to log and to pending one step. So the
	// RunStore gets persisted events in the order the log has them, even
	// when two goroutines emit at once.
	appendMu sync.Mutex
	// pending holds the persisted events that the RunStore doesn't have yet,
	// in log order. flush writes them. A failed write keeps them for the
	// next flush.
	pending []agent.Event

	// persistMu serializes flush with Subscribe's snapshot, so a snapshot
	// never sees the RunStore and persisted from two different flushes.
	persistMu sync.Mutex

	// persisted is the log offset through which this run's events have been
	// written to the RunStore. flush advances it once AppendEvents succeeds.
	// It is 0 when no RunStore is configured, so replay falls back to the
	// whole window.
	persisted atomic.Int64
}

// emit records an event on the retained log and delivers it synchronously to
// every local observer, returning the event's offset in the log. An event
// marked persist also joins pending, in the same step as the log append.
//
// The append happens before the fan-out and outside the observer lock. A web
// surface subscribes onto the log as its source of truth, so the log must
// record the event even if an observer blocks. The synchronous fan-out
// preserves the terminal rendering contract. A caller reading the renderer's
// io.Writer sees the event once emit returns.
func (s *eventSpine) emit(ev HostEvent) (offset int) {
	persist := ev.persist
	ev.persist = false
	s.appendMu.Lock()
	if persist {
		if stored, ok := storedEvent(ev); ok {
			s.pending = append(s.pending, stored)
		}
	}
	offset = s.log.Append(ev)
	s.appendMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.observers {
		o.On(ev)
	}
	return offset
}

// flush writes pending to runID and advances persisted past every event
// emitted before the write began. It does nothing without a store or a run,
// so events emitted before the session's first run wait for it. If the write
// fails, the events go back to the front of pending, and persisted stays.
func (s *eventSpine) flush(ctx context.Context, st agent.RunStore, runID string) error {
	if st == nil || runID == "" {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.appendMu.Lock()
	batch := s.pending
	s.pending = nil
	mark := s.log.Len()
	s.appendMu.Unlock()
	if len(batch) > 0 {
		err := appendStored(ctx, st, runID, batch)
		if err != nil {
			s.appendMu.Lock()
			s.pending = append(batch, s.pending...)
			s.appendMu.Unlock()
			return err
		}
	}
	// mark is in the log's absolute offset space, so this holds under a
	// bounded (evicting) log too.
	s.persisted.Store(int64(mark))
	return nil
}

// appendStored appends events to runID. A missing run is an error here,
// where the raw AppendEvents only reports Found=false. The caller created
// the run before it flushed, so a missing run means it disappeared.
func appendStored(ctx context.Context, st agent.RunStore, runID string, events []agent.Event) error {
	resp, err := st.AppendEvents(ctx, agent.AppendEventsRequest{RunID: runID, Events: events})
	if err != nil {
		return err
	}
	if !resp.Found {
		return fmt.Errorf("host: run %q disappeared from the store", runID)
	}
	return nil
}

// storedEvent is the RunStore's copy of a persisted host event. A runner
// event is stored as itself, and a team member's event as the member's
// runner event. The second result is false for a kind the RunStore doesn't
// hold.
func storedEvent(ev HostEvent) (agent.Event, bool) {
	switch ev.Kind {
	case HostRunnerEvent:
		return redactForPersist(ev.RunnerEvent), true
	case HostSubAgentEvent:
		return redactForPersist(ev.SubAgent.Event), true
	}
	return agent.Event{}, false
}

// redactForPersist strips TurnResult.Messages from a turn-end event
// before it goes into the persisted event log. The RunStore message log
// is the authoritative copy of those messages. Re-storing them inside
// the turn-end event doubles the payload (and, with large tool results,
// the offloaded stubs). The rest of the TurnResult (Text, Usage, Steps,
// FinishReason, Structured) is kept for replay and audit. Non turn-end
// events pass through unchanged. The original event and its TurnResult
// are never mutated. The copy is shallow with Messages nilled, so the
// live handler's view is untouched.
func redactForPersist(e agent.Event) agent.Event {
	if e.Kind != agent.EventTurnEnd || e.Result == nil {
		return e
	}
	trimmed := *e.Result
	trimmed.Messages = nil
	e.Result = &trimmed
	return e
}
