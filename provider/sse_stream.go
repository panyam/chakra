package provider

import (
	"context"
	"errors"
	"io"
	"strings"

	ssehttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// sseStream is the shared read loop for the streaming providers. The OpenAI
// and Anthropic streams used to have near-identical Recv() bodies. Each drained
// a queue, checked done, honored ctx cancellation, called ReadEvent, handled a
// partial event that arrives with EOF, and called TrimSpace. They differed only
// in how one SSE data payload decodes into Deltas. With one loop here, the two
// copies can't drift apart. Each provider embeds sseStream and supplies its own
// decode.
type sseStream struct {
	ctx    context.Context
	body   io.ReadCloser
	events *ssehttp.SSEEventReader
	queue  []agent.Delta
	done   bool

	// decode turns one non-empty, trimmed SSE data payload into zero or more
	// Deltas. done=true ends the stream on the provider's terminal sentinel
	// (OpenAI's "[DONE]", Anthropic's "message_stop"); a decode error surfaces
	// from Recv. It may keep per-stream state across calls (OpenAI's tool-call
	// index map), so it is a closure/method bound to the concrete stream.
	decode func(payload string) (deltas []agent.Delta, done bool, err error)
}

// Recv implements Stream. It returns queued Deltas one at a time, reading and
// decoding the next SSE event only when the queue is empty. A read can return
// a partial event together with io.EOF. Recv decodes that event first and
// surfaces EOF on the next call. A cancelled context takes precedence over a
// read error. A connection that breaks is agent.ErrReplyCut.
func (s *sseStream) Recv() (agent.Delta, error) {
	for {
		if len(s.queue) > 0 {
			d := s.queue[0]
			s.queue = s.queue[1:]
			return d, nil
		}
		if s.done {
			return agent.Delta{}, io.EOF
		}
		if err := s.ctx.Err(); err != nil {
			return agent.Delta{}, err
		}
		ev, err := s.events.ReadEvent()
		if err != nil {
			if ctxErr := s.ctx.Err(); ctxErr != nil {
				return agent.Delta{}, ctxErr
			}
			// A read can return a partial event together with io.EOF. Process
			// the event now and surface EOF on the next call.
			if !errors.Is(err, io.EOF) {
				return agent.Delta{}, cutOff(err)
			}
			if ev.Data == "" {
				return agent.Delta{}, err
			}
			s.done = true
		}
		payload := strings.TrimSpace(ev.Data)
		if payload == "" {
			continue
		}
		deltas, done, derr := s.decode(payload)
		if derr != nil {
			return agent.Delta{}, derr
		}
		if done {
			s.done = true
		}
		s.queue = append(s.queue, deltas...)
	}
}

// Close implements Stream: it closes the underlying response body.
func (s *sseStream) Close() error { return s.body.Close() }
