package common

import (
	"context"
	"testing"

	"github.com/panyam/chakra"
)

func TestMeterCountsStreamedAndGeneratedUsage(t *testing.T) {
	turn := func() agent.StubTurn {
		return agent.StubTurn{Deltas: []agent.Delta{
			{Kind: agent.DeltaText, Text: "ok"},
			{Kind: agent.DeltaUsage, Usage: &agent.Usage{InputTokens: 10, OutputTokens: 2}},
			{Kind: agent.DeltaFinish, FinishReason: "stop"},
		}}
	}
	m := &Meter{Provider: agent.NewStubProvider(turn(), turn())}
	s, err := m.Stream(context.Background(), agent.ProviderRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := s.Recv(); err != nil {
			break
		}
	}
	if _, err := m.Generate(context.Background(), agent.ProviderRequest{}); err != nil {
		t.Fatal(err)
	}
	if u := m.Take(); u.InputTokens != 20 || u.OutputTokens != 4 {
		t.Errorf("took %+v, want 20 in and 4 out", u)
	}
	if u := m.Take(); u.InputTokens != 0 {
		t.Errorf("second take = %+v, want zero", u)
	}
}
