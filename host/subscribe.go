package host

import (
	"context"
	"fmt"
	"iter"

	"github.com/panyam/chakra"
)

// subscribeBuffer smooths bursts on a Subscribe channel. It is not a
// correctness bound. The drain goroutine reads the retained event log at its
// own pace, so even a full buffer only slows the drain, never emit.
const subscribeBuffer = 64

// Subscribe returns a channel that replays the session's history and then
// follows it live, so a surface attaching mid-session (a web streamer, issue
// 1196) sees the whole conversation and every subsequent event. The channel
// closes when ctx is cancelled; the caller must drain it or cancel ctx to
// release the backing goroutine and its Queue subscription. A dropped consumer
// that wants the stream again simply calls Subscribe once more.
//
// Local observers are synchronous (issue 1194, emit's in-line fan-out).
// Subscribe is a separate async seam, so a slow remote consumer never stalls
// the terminal rendering contract. A slow consumer cannot block emit. emit only
// Appends (non-blocking) and fans out to local observers. This drain goroutine
// reads the log independently and blocks only itself.
//
// Replay stitches two sources together, so a persisted session loses nothing
// even when the event log is bounded and evicts old events.
//
//   - Deep history from the RunStore. It holds the turns already written to
//     the store, and the in-memory Queue may have evicted them since. After a
//     restart or a Resume it holds every turn of the run. When a RunStore is
//     configured and the run has persisted events, each stored runner event
//     is replayed as HostEvent{Kind: HostRunnerEvent}. The records that frame
//     each turn come back as the host events they were: HostUserInput,
//     HostTurnDone, HostTurnFailed and HostTurnCancelled (#681). A replayed
//     HostTurnDone has the TurnResult of the turn's runner turn-end event,
//     without its Messages. Other HostEvents (server-state, skills) are
//     ephemeral and not replayed, because the RunStore doesn't hold them.
//   - The unpersisted tail from the Queue, drained from persistedOffset. It
//     holds the in-progress turn plus any recent events not yet written to the
//     store. With a generous retention window, the Queue still retains this
//     whole range.
//
// The two halves meet exactly at persistedOffset with no overlap. The RunStore
// covers eventLog[0, persistedOffset), and the Queue drain starts at
// persistedOffset. After the tail, the goroutine follows the Queue's Notify for
// live events.
//
// Consistency works as snapshot-then-stream. The snapshot is three steps:
// subscribe to the Queue, read persistedOffset, and read the RunStore.
// Subscribe takes all three under the spine's persistMu. The flush also holds
// persistMu while it writes AppendEvents and advances persistedOffset. So a
// flush cannot interleave the snapshot, and the RunStore contents and
// persistedOffset are always read as one consistent pair. Imagine a two-step
// read without the lock instead. A flush could run between the two reads. If
// the RunStore got ahead of persistedOffset, replay would duplicate events. If
// persistedOffset got ahead of the RunStore, replay would leave a gap.
// Subscribe also subscribes to the Queue before it releases persistMu, so it
// misses no live Append between the tail read and going live. Once the
// snapshot is captured the lock is released and all delivery happens off-lock,
// so a slow consumer never blocks a turn. persistMu is held only while a flush
// writes, never for a whole turn, so a surface attaching mid-turn gets its
// replay at once.
//
// When no RunStore is configured, persistedOffset is always 0, so the replay
// is simply the whole retained Queue window (ReadFrom(0)) followed by live.
// A switch to another run (AttachRun, Resume, Fork) moves persistedOffset to
// the end of the log. Replay then starts from the new run's stored events,
// and the old run's events in the Queue are left out.
//
// HostElicitRequest is appended without an ask id. So Subscribe stamps its
// event-log offset onto the delivered copy here (stampAskID). That offset
// serves as the ask id, and E2's RespondToAsk resolves it through the log
// barrier. Deep-history events are runner events, never asks, so only the
// Queue tail and live events are stamped.
func (a *App) Subscribe(ctx context.Context) <-chan HostEvent {
	ch, _ := a.SubscribeFrom(ctx, "")
	return ch
}

// SubscribeFrom is Subscribe from a cursor: it sends the events strictly
// after the one whose HostEvent.Cursor is from, then follows the session
// live. An empty from replays the whole session, like Subscribe. Say a web
// client saw cursor C, lost its connection, and reconnects, maybe to a host
// that restarted since. SubscribeFrom(C) sends it exactly what it missed:
// no event twice and no persisted event left out.
//
// The replay comes from the Queue while the Queue still holds the event at
// from, so ephemeral events (server state, skills) come back too. Otherwise
// it comes from the RunStore and then the Queue, as in Subscribe, and the
// ephemeral events since from are gone. A replayed HostTurnDone has its
// Result, also when its turn began before from.
//
// A cursor this session can't resume from returns ErrCursorExpired: one
// from another run, one past every event the session has, a malformed one,
// or one whose events the RunStore no longer holds. The caller falls back to
// a full replay. A RunStore read that fails returns its error.
func (a *App) SubscribeFrom(ctx context.Context, from string) (<-chan HostEvent, error) {
	var c *cursor
	if from != "" {
		parsed, err := parseCursor(from)
		if err != nil {
			return nil, err
		}
		c = &parsed
	}
	// Snapshot under persistMu so a flush or a run switch cannot change the
	// RunStore, persistedOffset or the run between the reads below.
	// Subscribe to the Queue first, so any Append after this point wakes the
	// subscription. The tail read may also pick up that Append, and the
	// extra signal is harmless. Any Append before this point is already in
	// the tail.
	a.events.persistMu.Lock()
	sub := a.events.log.Subscribe()
	plan, err := a.replayPlanLocked(ctx, c, 0)
	a.events.persistMu.Unlock()
	if err != nil {
		sub.Close()
		return nil, err
	}

	out := make(chan HostEvent, subscribeBuffer)
	go func() {
		defer close(out)
		defer sub.Close()

		for ev := range a.replayed(plan) {
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
		// Then live: follow the Queue from where the replay ended.
		off := plan.next
		for {
			select {
			case <-ctx.Done():
				return
			case <-sub.Notify():
				evs, n := a.events.log.ReadFrom(off)
				start := n - len(evs)
				for i, e := range evs {
					stampAskID(&e, start+i)
					select {
					case out <- e:
					case <-ctx.Done():
						return
					}
				}
				off = n
			}
		}
	}()
	return out, nil
}

// replay is what one subscription sends before it goes live: deep, the
// RunStore's events after stored event deepBase, then tail, the Queue's
// events from log offset tailStart. next is the log offset to follow from.
//
// seed holds the stored events after seedBase and up to deepBase. They aren't
// sent. They give the replayer the turn that deep starts in.
//
// more is true when max cut deep short. The plan then has no tail, and the
// events after deep are still in the RunStore.
type replay struct {
	runID     string
	seed      []agent.Event
	seedBase  int
	deep      []agent.Event
	deepBase  int
	more      bool
	tail      []HostEvent
	tailStart int
	next      int
}

// replayed returns the plan's events in order, as a live subscriber got them.
func (a *App) replayed(plan replay) iter.Seq[HostEvent] {
	return func(yield func(HostEvent) bool) {
		// Deep history from the RunStore: runner events and the records that
		// frame each turn, never asks. deep[i] is stored event deepBase+i+1,
		// which is its seq.
		var owners toolOwners
		var rp replayer
		for i, e := range plan.seed {
			rp.at(plan.runID, plan.seedBase+i+1, e)
		}
		for i, e := range plan.deep {
			seq := plan.deepBase + i + 1
			ev, ok := rp.at(plan.runID, seq, e)
			if !ok {
				continue
			}
			if ev.Kind == HostRunnerEvent {
				owners.stamp(&ev, a.ownerOf)
			}
			ev.RunID = plan.runID
			ev.Cursor = cursor{run: plan.runID, seq: seq}.String()
			if !yield(ev) {
				return
			}
		}
		// The Queue tail. tail[i] is at log offset tailStart+i.
		for i, e := range plan.tail {
			stampAskID(&e, plan.tailStart+i)
			if !yield(e) {
				return
			}
		}
	}
}

// replayPlanLocked works out what a subscription from c replays. A nil c
// replays the whole session. A positive max is the most stored events to read
// for deep. Caller holds persistMu.
func (a *App) replayPlanLocked(ctx context.Context, c *cursor, max int) (replay, error) {
	s := a.events
	plan := replay{runID: a.session.currentRunID()}
	p := int(s.persisted.Load())
	s.appendMu.Lock()
	last, seg := s.last, s.segStart
	s.appendMu.Unlock()

	from := 0
	if c != nil {
		if c.run != "" && c.run != plan.runID {
			return replay{}, fmt.Errorf("%w: cursor is from run %q, the session is on %q", ErrCursorExpired, c.run, plan.runID)
		}
		if c.seq > last.seq {
			return replay{}, fmt.Errorf("%w: cursor %s is past the session's last event", ErrCursorExpired, c)
		}
		if c.k > 0 && c.epoch != last.epoch {
			// An ephemeral event from before a restart or a run switch. It is
			// gone, so resume after the stored event before it.
			c.k, c.epoch = 0, ""
		}
		// While the Queue still holds the run's events up to c, it alone
		// covers the replay, ephemeral events included.
		evs, next := s.log.ReadFrom(seg)
		if len(evs) > 0 && !mustParseCursor(evs[0].Cursor).after(*c) {
			i := 0
			for i < len(evs) && !mustParseCursor(evs[i].Cursor).after(*c) {
				i++
			}
			plan.tail, plan.tailStart, plan.next = evs[i:], next-len(evs)+i, next
			return plan, nil
		}
		from = c.seq
	}

	if n := s.stored; a.session.store != nil && plan.runID != "" && n > from {
		want := n - from
		if max > 0 && want > max {
			want = max
		}
		resp, err := agent.ListRunEvents(ctx, a.session.store, agent.ListRunEventsRequest{RunID: plan.runID, After: from, Limit: want, KeepBlobs: true})
		if err != nil {
			return replay{}, fmt.Errorf("host: loading run %q for replay: %w", plan.runID, err)
		}
		if !resp.Found || len(resp.Events) < want {
			if c != nil {
				return replay{}, fmt.Errorf("%w: the store no longer holds run %q's events", ErrCursorExpired, plan.runID)
			}
		} else {
			plan.deep, plan.deepBase = resp.Events, from
			if plan.seed, plan.seedBase, err = turnSeed(ctx, a.session.store, plan.runID, from); err != nil {
				return replay{}, fmt.Errorf("host: loading run %q for replay: %w", plan.runID, err)
			}
			if from+want < n {
				plan.more = true
				return plan, nil
			}
		}
	}
	tail, next := s.log.ReadFrom(p)
	start := next - len(tail)
	if c != nil {
		for len(tail) > 0 && !mustParseCursor(tail[0].Cursor).after(*c) {
			tail, start = tail[1:], start+1
		}
	}
	plan.tail, plan.tailStart, plan.next = tail, start, next
	return plan, nil
}

// seedPage is the size of turnSeed's first read. Each read after it doubles.
const seedPage = 64

// turnSeed returns the stored events of run between the last finished turn and
// event from, and the seq of the event before them. It reads backward from
// there, so a resume near the end of a long run doesn't read the run. A turn
// that opened in that range is still open at from, or no turn is.
func turnSeed(ctx context.Context, st agent.RunStore, run string, from int) (seed []agent.Event, base int, err error) {
	for end, size := from, seedPage; end > 0; size *= 2 {
		start := max(end-size, 0)
		resp, err := agent.ListRunEvents(ctx, st, agent.ListRunEventsRequest{RunID: run, After: start, Limit: end - start, KeepBlobs: true})
		if err != nil {
			return nil, 0, err
		}
		for i := len(resp.Events) - 1; i >= 0; i-- {
			if closesTurn(resp.Events[i]) {
				return append(resp.Events[i+1:], seed...), start + i + 1, nil
			}
		}
		seed = append(resp.Events, seed...)
		end = start
	}
	return seed, 0, nil
}

// mustParseCursor parses a cursor the spine wrote. Those always parse, so a
// failure yields the zero cursor rather than an error.
func mustParseCursor(s string) cursor {
	c, _ := parseCursor(s)
	return c
}

// stampAskID stamps the event-log offset as the ask id on a HostElicitRequest,
// so a remote surface reads the id off the frame and answers via
// RespondToAsk(offset). A no-op for other kinds. ev points at a delivered copy
// (HostEvent is a value), never the stored log entry.
func stampAskID(ev *HostEvent, offset int) {
	if ev.Kind == HostElicitRequest {
		ev.AskID = int64(offset)
	}
}
