package eval

import (
	"context"
	"sync"

	"github.com/panyam/chakra"
)

// userMeter counts what a SuiteCase's User spends through the provider the
// suite hands it, so CaseReport.UserUsage can report it.
type userMeter struct {
	agent.Provider
	mu    sync.Mutex
	usage agent.Usage
}

func (m *userMeter) add(u *agent.Usage) {
	if u == nil {
		return
	}
	m.mu.Lock()
	m.usage = m.usage.Add(*u)
	m.mu.Unlock()
}

// spent is what the meter counted, keyed as Setup.Usage is.
func (m *userMeter) spent() map[string]agent.Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return map[string]agent.Usage{"": m.usage}
}

func (m *userMeter) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(m.Provider)
}

func (m *userMeter) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	resp, err := m.Provider.Generate(ctx, req)
	if resp != nil {
		m.add(resp.Usage)
	}
	return resp, err
}

func (m *userMeter) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	s, err := m.Provider.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	return &userMeterStream{Stream: s, m: m}, nil
}

type userMeterStream struct {
	agent.Stream
	m *userMeter
}

func (s *userMeterStream) Recv() (agent.Delta, error) {
	d, err := s.Stream.Recv()
	if err == nil && d.Kind == agent.DeltaUsage {
		s.m.add(d.Usage)
	}
	return d, err
}
