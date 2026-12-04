package eval

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// slowProvider answers each request after a pause, and records how many
// requests it held at once.
type slowProvider struct {
	now, peak atomic.Int32
}

func (p *slowProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	n := p.now.Add(1)
	defer p.now.Add(-1)
	for {
		old := p.peak.Load()
		if n <= old || p.peak.CompareAndSwap(old, n) {
			break
		}
	}
	time.Sleep(30 * time.Millisecond)
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok " + req.Messages[len(req.Messages)-1].Text}).Generate(ctx, req)
}

func (p *slowProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	resp, err := p.Generate(ctx, req)
	if err != nil {
		return nil, err
	}
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: resp.Text}).Stream(ctx, req)
}

func TestConcurrencyRunsCasesAtOnceAndKeepsTheirOrder(t *testing.T) {
	p := &slowProvider{}
	var cases []SuiteCase
	for i := range 8 {
		name := fmt.Sprintf("case %d", i)
		cases = append(cases, Single(Case{Name: name, Input: name}, Contains(name), NoError()))
	}
	var mu sync.Mutex
	heard := 0
	s := Suite{Config: agent.RunnerConfig{Provider: p}, Cases: cases, Concurrency: 4, Repeats: 2,
		OnCase: func(int, CaseReport) { mu.Lock(); heard++; mu.Unlock() }}
	r := s.Run(context.Background())
	if r.Passed != 16 || heard != 16 {
		t.Fatalf("passed %d, heard %d; want 16 and 16", r.Passed, heard)
	}
	if peak := p.peak.Load(); peak < 2 || peak > 4 {
		t.Errorf("at most %d requests ran at once, want 2 to 4", peak)
	}
	for i, c := range r.Cases {
		if want := fmt.Sprintf("case %d", i%8); c.Case != want || c.Run != i/8 {
			t.Errorf("report %d is %q run %d, want %q run %d", i, c.Case, c.Run, want, i/8)
		}
	}
}

func TestNoConcurrencyRunsOneCaseAtATime(t *testing.T) {
	p := &slowProvider{}
	cases := []SuiteCase{
		Single(Case{Name: "a", Input: "a"}, NoError()),
		Single(Case{Name: "b", Input: "b"}, NoError()),
	}
	Suite{Config: agent.RunnerConfig{Provider: p}, Cases: cases}.Run(context.Background())
	if peak := p.peak.Load(); peak != 1 {
		t.Errorf("%d requests ran at once, want 1", peak)
	}
}
