package research

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
)

// effortRecorder answers as the scripted model and notes each request's
// effort under the ladder step running at the time, apart for the lead
// agent and the sub-agents.
type effortRecorder struct {
	agent.Provider
	mu    sync.Mutex
	step  string
	lead  map[string][]string
	child map[string][]string
}

func (r *effortRecorder) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(r.Provider)
}

func (r *effortRecorder) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	r.mu.Lock()
	if strings.HasPrefix(req.Instructions, "You research one task in") {
		r.child[r.step] = append(r.child[r.step], req.Effort)
	} else {
		r.lead[r.step] = append(r.lead[r.step], req.Effort)
	}
	r.mu.Unlock()
	return r.Provider.Stream(ctx, req)
}

func effortConfig(p agent.Provider) agent.RunnerConfig {
	return agent.RunnerConfig{Provider: p, Instructions: Instructions, MaxSteps: Agent().MaxSteps}
}

// The second row asks the sub-agents for minimal effort on every call, and
// leaves the lead agent's calls at the connection's effort. The first row
// asks for no effort anywhere. The scripted model ignores effort, so both
// rows pass the same cases.
func TestOnlyTheSubAgentsAskForMinimalEffort(t *testing.T) {
	l, stop, err := EffortLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if len(l.Steps) != 2 || l.Steps[0].Name != "+ sub-agents" || l.Steps[1].Name != "sub-agents at minimal" {
		t.Fatalf("steps %v, want + sub-agents then sub-agents at minimal", l.Steps)
	}
	rec := &effortRecorder{Provider: Scripted(), lead: map[string][]string{}, child: map[string][]string{}}
	for i := range l.Steps {
		name, configure := l.Steps[i].Name, l.Steps[i].Configure
		l.Steps[i].Configure = func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
			rec.mu.Lock()
			rec.step = name
			rec.mu.Unlock()
			return configure(cfg)
		}
	}
	r := l.Run(context.Background(), eval.Suite{Config: effortConfig(rec)})
	for _, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != r.Steps[0].Report.Passed {
			t.Errorf("%s passed %d, and %s passed %d: the scripted model ignores effort", s.Step, s.Report.Passed, r.Steps[0].Step, r.Steps[0].Report.Passed)
		}
	}
	check := func(who string, got map[string][]string, step, want string) {
		t.Helper()
		if len(got[step]) == 0 {
			t.Errorf("%s: the %s made no model calls", step, who)
		}
		for _, e := range got[step] {
			if e != want {
				t.Errorf("%s: the %s asked for effort %q, want %q", step, who, e, want)
				return
			}
		}
	}
	check("lead agent", rec.lead, "+ sub-agents", "")
	check("sub-agents", rec.child, "+ sub-agents", "")
	check("lead agent", rec.lead, "sub-agents at minimal", "")
	check("sub-agents", rec.child, "sub-agents at minimal", "minimal")
}

type effortCaps struct {
	agent.Provider
	efforts []string
}

func (p effortCaps) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Effort: p.efforts}
}

// The sub-agents get minimal where the provider sends it, as Gemini's
// does, and low where it doesn't, as Anthropic's SDK provider doesn't.
func TestTheSubAgentsGetTheLowestEffortTheProviderSends(t *testing.T) {
	for _, tc := range []struct {
		sends []string
		want  string
	}{
		{[]string{"minimal", agent.EffortLow, agent.EffortHigh}, "minimal"},
		{[]string{agent.EffortLow, agent.EffortHigh, "max"}, agent.EffortLow},
		{nil, ""},
	} {
		if got := subAgentEffort(effortCaps{efforts: tc.sends}); got != tc.want {
			t.Errorf("on a provider that sends %v, the sub-agents get %q, want %q", tc.sends, got, tc.want)
		}
	}
	l, stop, err := effortLadderFor(effortCaps{efforts: []string{agent.EffortLow, agent.EffortHigh}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if got := l.Steps[1].Name; got != "sub-agents at low" {
		t.Errorf("second row %q on a provider without minimal, want sub-agents at low", got)
	}
}

// A connection whose provider sends no effort fails the first row with one
// error, before any case runs.
func TestTheResearchEffortLadderNeedsAProviderThatSendsEffort(t *testing.T) {
	l, stop, err := EffortLadder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	stub := chakratest.NewStubProvider()
	r := l.Run(context.Background(), eval.Suite{Config: effortConfig(stub)})
	if e := r.Steps[0].Err; !strings.Contains(e, "asks the sub-agents for minimal or low effort") {
		t.Errorf("first row's error = %q", e)
	}
	if n := len(stub.Requests()); n != 0 {
		t.Errorf("%d model calls, want 0", n)
	}
}

// The main ladder's sub-agents ask for the lowest effort the provider
// sends from the step that adds them on (#439). The lead agent's calls keep
// the connection's effort on every step.
func TestTheMainLaddersSubAgentsAskForMinimalEffort(t *testing.T) {
	l, stop, err := Ladder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	rec := &effortRecorder{Provider: Scripted(), lead: map[string][]string{}, child: map[string][]string{}}
	for i := range l.Steps {
		name, configure := l.Steps[i].Name, l.Steps[i].Configure
		l.Steps[i].Configure = func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
			rec.mu.Lock()
			rec.step = name
			rec.mu.Unlock()
			return configure(cfg)
		}
	}
	r := l.Run(context.Background(), eval.Suite{Config: effortConfig(rec)})
	at := slices.IndexFunc(r.Steps, func(s eval.StepReport) bool { return s.Step == subAgentsStep })
	if at < 0 {
		t.Fatalf("no %s step in %v", subAgentsStep, l.Steps)
	}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		for _, e := range rec.lead[s.Step] {
			if e != "" {
				t.Errorf("%s: the lead agent asked for effort %q, want the connection's", s.Step, e)
				break
			}
		}
		if i < at {
			continue
		}
		if len(rec.child[s.Step]) == 0 {
			t.Errorf("%s: the sub-agents made no model calls", s.Step)
		}
		for _, e := range rec.child[s.Step] {
			if e != "minimal" {
				t.Errorf("%s: a sub-agent asked for effort %q, want minimal", s.Step, e)
				break
			}
		}
	}
}
