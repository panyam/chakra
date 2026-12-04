package chakratest

import (
	"context"
	"fmt"
	"io"
	"sync"

	agent "github.com/panyam/chakra"
)

// StubTurn scripts one model call for StubProvider. Set Deltas to play a
// stream verbatim. Or set Text, ToolCalls and FinishReason, and the turn is
// composed into the canonical delta sequence. That sequence is the text,
// then the logprobs, then a tool-call start and args for each call, then the
// finish.
type StubTurn struct {
	Deltas       []agent.Delta
	Text         string
	ToolCalls    []agent.ToolCall
	FinishReason string
	// Logprobs, when set, play as one DeltaLogprobs after the text.
	Logprobs []agent.TokenLogprob
	// Err, when set, fails the call instead of playing anything.
	Err error
}

// StubProvider is the deterministic Provider used by tests. It plays scripted
// turns in order and records every request it receives. It is safe for
// concurrent use, and turns are consumed in call order.
type StubProvider struct {
	mu       sync.Mutex
	turns    []StubTurn
	next     int
	requests []agent.ProviderRequest
}

// NewStubProvider returns a provider that plays turns in order and errors
// when called past the script.
func NewStubProvider(turns ...StubTurn) *StubProvider {
	return &StubProvider{turns: turns}
}

// Requests returns a copy of every ProviderRequest received so far, in call
// order. Use it to assert what the Runner actually sent the model.
func (s *StubProvider) Requests() []agent.ProviderRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]agent.ProviderRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *StubProvider) take(req agent.ProviderRequest) (StubTurn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.next >= len(s.turns) {
		return StubTurn{}, fmt.Errorf("agent: stub provider exhausted after %d turns", len(s.turns))
	}
	t := s.turns[s.next]
	s.next++
	return t, nil
}

func (t StubTurn) deltas() []agent.Delta {
	if t.Deltas != nil {
		return t.Deltas
	}
	var out []agent.Delta
	if t.Text != "" {
		out = append(out, agent.Delta{Kind: agent.DeltaText, Text: t.Text})
	}
	if len(t.Logprobs) > 0 {
		out = append(out, agent.Delta{Kind: agent.DeltaLogprobs, Logprobs: t.Logprobs})
	}
	for i, tc := range t.ToolCalls {
		out = append(out, agent.Delta{Kind: agent.DeltaToolCallStart, Index: i, ToolCallID: tc.ID, ToolName: tc.Name, Text: string(tc.Args.Raw())})
	}
	reason := t.FinishReason
	if reason == "" {
		if len(t.ToolCalls) > 0 {
			reason = "tool_calls"
		} else {
			reason = "stop"
		}
	}
	return append(out, agent.Delta{Kind: agent.DeltaFinish, FinishReason: reason})
}

// Stream implements Provider.
func (s *StubProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	turn, err := s.take(req)
	if err != nil {
		return nil, err
	}
	if turn.Err != nil {
		return nil, turn.Err
	}
	return &stubStream{deltas: turn.deltas()}, nil
}

// Generate implements Provider by folding the scripted turn.
func (s *StubProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	turn, err := s.take(req)
	if err != nil {
		return nil, err
	}
	if turn.Err != nil {
		return nil, turn.Err
	}
	var acc agent.DeltaAccumulator
	for _, d := range turn.deltas() {
		acc.Add(d)
	}
	return acc.Result(), nil
}

type stubStream struct {
	deltas []agent.Delta
	i      int
}

// Recv implements Stream.
func (s *stubStream) Recv() (agent.Delta, error) {
	if s.i >= len(s.deltas) {
		return agent.Delta{}, io.EOF
	}
	d := s.deltas[s.i]
	s.i++
	return d, nil
}

// Close implements Stream.
func (s *stubStream) Close() error { return nil }
