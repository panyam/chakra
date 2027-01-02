package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	// mustFinish makes a stream without a finish a cut one (#806). A proxy that
	// loses the model server can end its own response normally, and half a reply
	// then looks like a whole one. finished is set by a DeltaFinish, and done by
	// the terminal sentinel. Either is enough. ended means the body has no more.
	mustFinish, finished, ended bool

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
// read error. A connection that breaks is agent.ErrReplyCut, and so is a
// stream that ends before its finish when mustFinish is set.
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
		if s.ended {
			return agent.Delta{}, s.end()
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
				return agent.Delta{}, CutOff(err)
			}
			s.ended = true
		}
		payload := strings.TrimSpace(ev.Data)
		if payload == "" {
			continue
		}
		deltas, done, derr := s.decode(payload)
		if derr != nil {
			if s.ended && s.mustFinish && !json.Valid([]byte(payload)) {
				return agent.Delta{}, CutOff(derr) // the event itself was cut
			}
			return agent.Delta{}, derr
		}
		for _, d := range deltas {
			s.finished = s.finished || d.Kind == agent.DeltaFinish
		}
		if done {
			s.done = true
		}
		s.queue = append(s.queue, deltas...)
	}
}

// end is the error for a body that has ended, which is io.EOF for a whole reply.
func (s *sseStream) end() error {
	if s.mustFinish && !s.finished {
		return CutOff(io.ErrUnexpectedEOF)
	}
	return io.EOF
}

// Close implements Stream: it closes the underlying response body.
func (s *sseStream) Close() error { return s.body.Close() }

// streamError is the "error" field of a stream event, which a server sends when
// it fails after it began to answer. Servers write an object with a message, or
// only a string. The Runner doesn't send such a call again, since many of these
// errors are permanent (#806).
type streamError struct {
	sent bool
	text string
}

func (e *streamError) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	*e = streamError{sent: true, text: string(b)}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &obj) == nil && obj.Message != "" {
		e.text = obj.Message
	} else {
		json.Unmarshal(b, &e.text)
	}
	return nil
}

func (e streamError) err() error { return fmt.Errorf("agent: stream error: %s", e.text) }
