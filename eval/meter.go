package eval

import (
	"context"
	"sync"

	"github.com/panyam/chakra"
)

// Meter wraps a Provider and counts the tokens every call through it spends.
//
// Picture a memory arm whose extract tool asks a model to pull facts out of
// one session. The agent's turns count their own model calls, but the
// tool's call happens inside a tool, so TurnResult.Usage leaves it out. The
// tool calls its model through a Meter instead, and the arm hands Spent to
// the suite as Setup.Spent. Then the case's Usage and its cost count it.
//
// It counts both Generate and Stream calls, and is safe for concurrent use,
// since a step's tool calls run in parallel.
type Meter struct {
	agent.Provider
	model string
	mu    sync.Mutex
	usage agent.Usage
}

// NewMeter wraps p. Spent reports what it counted under model, so "" means
// the suite's ModelName, as in Setup.Usage.
func NewMeter(p agent.Provider, model string) *Meter {
	return &Meter{Provider: p, model: model}
}

func (m *Meter) add(u *agent.Usage) {
	if u == nil {
		return
	}
	m.mu.Lock()
	m.usage = m.usage.Add(*u)
	m.mu.Unlock()
}

// Spent is what the meter has counted so far, under its model name, keyed as
// Setup.Usage is. Its signature fits Setup.Spent.
func (m *Meter) Spent() map[string]agent.Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return map[string]agent.Usage{m.model: m.usage}
}

// ProviderCapabilities reports the wrapped provider's capabilities, so
// metering a provider changes nothing a Runner checks.
func (m *Meter) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(m.Provider)
}

// Generate calls the wrapped provider and counts the response's usage.
func (m *Meter) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	resp, err := m.Provider.Generate(ctx, req)
	if resp != nil {
		m.add(resp.Usage)
	}
	return resp, err
}

// Stream calls the wrapped provider and counts the usage delta as it
// arrives.
func (m *Meter) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	s, err := m.Provider.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	return &meterStream{Stream: s, m: m}, nil
}

type meterStream struct {
	agent.Stream
	m *Meter
}

func (s *meterStream) Recv() (agent.Delta, error) {
	d, err := s.Stream.Recv()
	if err == nil && d.Kind == agent.DeltaUsage {
		s.m.add(d.Usage)
	}
	return d, err
}
