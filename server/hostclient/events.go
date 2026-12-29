package hostclient

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
)

// EventOptions says what Events does with the session's events. All the
// callbacks run on the goroutine that called Events, one at a time and in
// order, so they need no lock against each other. A slow one delays the rest
// of this client's events and nobody else's.
type EventOptions struct {
	// Event gets each event once.
	Event func(host.HostEvent)

	// After is the HostEvent.Cursor to start after. Empty starts from the
	// session's first event.
	After string

	// Reset runs when the server can't continue from the last event, for
	// example after the session switched to another run. The session's events
	// then come again from the start, so clear what the earlier ones built.
	Reset func()

	// Connection runs when the connection opens, drops, or fails to open. A
	// terminal can show "reconnecting" from it.
	Connection func(ConnectionState)
}

// ConnectionState is the state of the event stream.
type ConnectionState struct {
	// Open is true once the server is streaming events.
	Open bool
	// Err says why the stream isn't open. It is io.EOF when the server ended
	// the stream normally, as one with a watch window does.
	Err error
	// RetryIn is the wait before the next attempt, when Open is false.
	RetryIn time.Duration
}

// Events sends the session's events to o.Event, first the past ones and then
// new ones as they happen, until ctx ends. When the connection drops it
// connects again and continues after the last event, so no event comes twice
// and no stored event is missed.
//
// It returns ctx's error when ctx ends. It returns early only when trying
// again can't help: the session doesn't exist, or the token is missing, wrong
// or for another user.
func (s *Session) Events(ctx context.Context, o EventOptions) error {
	cursor, attempt := o.After, 0
	for {
		opened, err := s.stream(ctx, &cursor, o)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if refused(err) {
			return err
		}
		if connect.CodeOf(err) == connect.CodeOutOfRange && cursor != "" {
			cursor = ""
			if o.Reset != nil {
				o.Reset()
			}
			continue
		}
		if opened {
			attempt = 0
		}
		attempt++
		delay := s.c.delay(attempt)
		if o.Connection != nil {
			o.Connection(ConnectionState{Err: err, RetryIn: delay})
		}
		if !wait(ctx, delay) {
			return ctx.Err()
		}
	}
}

// stream reads one connection until it ends, moving cursor past each event it
// delivers. opened is true once the server sent its first frame.
func (s *Session) stream(ctx context.Context, cursor *string, o EventOptions) (opened bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := s.c.rpc.Watch(ctx, connect.NewRequest(&webv1.WatchRequest{SessionId: s.id, ResumeCursor: *cursor}))
	if err != nil {
		return false, err
	}
	defer st.Close()
	for st.Receive() {
		if !opened {
			opened = true
			if o.Connection != nil {
				o.Connection(ConnectionState{Open: true})
			}
		}
		// The first frame is empty. It only opens the stream.
		if st.Msg().GetKind() == "" {
			continue
		}
		ev := decode(st.Msg())
		if ev.Cursor != "" {
			*cursor = ev.Cursor
		}
		if o.Event != nil {
			o.Event(ev)
		}
	}
	if err := st.Err(); err != nil {
		return opened, err
	}
	return opened, io.EOF
}

// decode reads a frame's event. A payload this build can't read, for example
// from a newer server, still gives an event with its kind, so one bad frame
// doesn't end the stream.
func decode(f *webv1.Frame) host.HostEvent {
	var ev host.HostEvent
	if err := json.Unmarshal(f.GetPayload(), &ev); err != nil {
		// The cursor may be readable even when another field isn't.
		var c struct{ Cursor string }
		_ = json.Unmarshal(f.GetPayload(), &c)
		return host.HostEvent{Kind: host.HostEventKind(f.GetKind()), Cursor: c.Cursor}
	}
	return ev
}
