package eval

import (
	"context"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// A Meter counts Generate and Stream calls under its model name, including
// calls made in parallel, as a step's tool calls are.
func TestMeterCountsGenerateAndStreamUnderItsModel(t *testing.T) {
	turns := make([]chakratest.StubTurn, 8)
	for i := range turns {
		turns[i] = usageTurn("x", 100, 10)
	}
	m := NewMeter(chakratest.NewStubProvider(turns...), "extractor")
	req := agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "q"}}}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := m.Generate(context.Background(), req); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			s, err := m.Stream(context.Background(), req)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			for {
				d, err := s.Recv()
				if err != nil || d.Kind == agent.DeltaFinish {
					return
				}
			}
		}()
	}
	wg.Wait()
	got := m.Spent()
	if len(got) != 1 || got["extractor"].InputTokens != 800 || got["extractor"].OutputTokens != 80 {
		t.Errorf("spent = %+v, want 800 in and 80 out under extractor", got)
	}
}
