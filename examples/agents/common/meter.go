package common

import (
	"context"
	"sync"

	"github.com/panyam/chakra"
)

// Meter counts what the model calls through it spend. A turn's Usage
// leaves out calls made outside the turn's Runner, such as a sub-agent's,
// a critic's or a summarizer's. A step routes those through a Meter, and
// each case's eval.Setup.Spent reports what Take returns.
type Meter struct {
	agent.Provider
	mu    sync.Mutex
	usage agent.Usage
}

func (m *Meter) add(u *agent.Usage) {
	if u == nil {
		return
	}
	m.mu.Lock()
	m.usage = m.usage.Add(*u)
	m.mu.Unlock()
}

// Take returns what the meter counted since the last Take, and starts
// again from zero.
func (m *Meter) Take() agent.Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.usage
	m.usage = agent.Usage{}
	return u
}

// ProviderCapabilities reports the wrapped provider's capabilities.
func (m *Meter) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(m.Provider)
}

// Generate calls the wrapped provider and counts the reply's usage.
func (m *Meter) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	resp, err := m.Provider.Generate(ctx, req)
	if resp != nil {
		m.add(resp.Usage)
	}
	return resp, err
}

// Stream calls the wrapped provider and counts each usage delta.
func (m *Meter) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	s, err := m.Provider.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	return &meteredStream{Stream: s, m: m}, nil
}

type meteredStream struct {
	agent.Stream
	m *Meter
}

func (s *meteredStream) Recv() (agent.Delta, error) {
	d, err := s.Stream.Recv()
	if err == nil && d.Kind == agent.DeltaUsage {
		s.m.add(d.Usage)
	}
	return d, err
}
