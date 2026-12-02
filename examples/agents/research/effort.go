package research

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// lowEfforts are the levels the sub-agents can get, in both ladders,
// lowest first. Gemini sends minimal. Anthropic's SDK provider has no
// minimal, so its sub-agents get low.
var lowEfforts = []string{"minimal", agent.EffortLow}

// subAgentEffort is the lowest level of lowEfforts that p sends. A nil p,
// as in a test that builds the ladder without a model, gets minimal. It
// returns "" when p sends none of them.
func subAgentEffort(p agent.Provider) string {
	if p == nil {
		return lowEfforts[0]
	}
	sends := agent.CapabilitiesOf(p).Effort
	for _, e := range lowEfforts {
		if slices.Contains(sends, e) {
			return e
		}
	}
	return ""
}

// lowEffortStages are the main ladder's stages for each sub-agent (#439).
// They ask for the lowest effort p sends, which is minimal on Gemini and low
// on Anthropic. The effort ladder found the sub-agents' narrow tasks pass as
// often at minimal on Flash-Lite, for 40% less per correct answer. A
// provider that sends neither level gets no stage, so its sub-agents keep
// the connection's effort.
func lowEffortStages(p agent.Provider) []agent.StepStage {
	if e := subAgentEffort(p); e != "" {
		return []agent.StepStage{effortStage(e)}
	}
	return nil
}

// effortStage asks for effort e on each model call it sees. It is a request
// stage, since an effort is a choice about one call and joins no record.
func effortStage(e string) agent.StepStage {
	return agent.StepStage{
		Name:  "research.effort",
		Scope: agent.ScopeRequest,
		Run: func(_ context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			v.Generation.Effort = e
			return v, nil
		},
	}
}

// EffortLadder asks whether the sub-agents need to think (#424). Each task
// they get is narrow, such as finding one fact in one source, yet on
// Flash-Lite at medium effort they sent 25 times the reasoning tokens per
// correct answer. The ladder has two rows, both the main ladder through
// its sub-agents step. The first keeps the connection's effort everywhere.
// The second asks the sub-agents for the lowest effort the provider sends,
// minimal on Gemini and low on Anthropic, and leaves the lead agent at the
// connection's effort. Run it with make exercise AGENT=research
// LADDER=effort.
func EffortLadder(ctx context.Context) (eval.Ladder, func(), error) {
	m, _ := common.ModelOf(ctx)
	return effortLadderFor(m.Provider)
}

// effortLadderFor builds the effort ladder for a run on p.
func effortLadderFor(p agent.Provider) (eval.Ladder, func(), error) {
	r, err := newRig()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	all := r.steps()
	i := slices.IndexFunc(all, func(s eval.Step) bool { return s.Name == subAgentsStep })
	before := all[:i]
	// through applies the main ladder's steps before the sub-agents to
	// cfg, then adds sub-agents with childStages.
	through := func(cfg agent.RunnerConfig, childStages []agent.StepStage) (agent.RunnerConfig, error) {
		for _, s := range before {
			next, err := s.Configure(cfg)
			if err != nil {
				return cfg, fmt.Errorf("%s: %w", s.Name, err)
			}
			cfg = next
		}
		return withSubAgents(cfg, r.c, r.st, childStages)
	}
	level := subAgentEffort(p)
	name := "sub-agents at " + cmp.Or(level, lowEfforts[0])
	// Each row builds from the config the ladder started with, so the
	// second differs from the first only in the sub-agents' effort.
	var base agent.RunnerConfig
	return eval.Ladder{
		Name: "research effort",
		Steps: []eval.Step{
			{Name: subAgentsStep, Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				// Check the second row's effort here, so a connection that
				// can't send it fails before any case runs.
				if sends := agent.CapabilitiesOf(cfg.Provider).Effort; level == "" || !slices.Contains(sends, level) {
					return cfg, fmt.Errorf("research's effort ladder asks the sub-agents for minimal or low effort, and this connection's provider sends %v", sends)
				}
				base = cfg
				return through(cfg, nil)
			}},
			{Name: name, Configure: func(agent.RunnerConfig) (agent.RunnerConfig, error) {
				return through(base, []agent.StepStage{effortStage(level)})
			}},
		},
		Cases: r.cases,
	}, func() {}, nil
}
