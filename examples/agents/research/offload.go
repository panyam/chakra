package research

import (
	"context"
	"sync"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// offloadStep names the offload ladder's second row.
const offloadStep = "+ offloaded pages"

// OffloadLadder asks whether the agents need whole pages in view (#442).
// Every step resends the history, and with it every page fetched so far,
// so input is most of what research costs. The ladder has two rows, both
// the main ladder through its sub-agents step. In the second, fetch
// returns the whole page, and an OffloadingSource replaces a page of 4 KB
// or more with its first 400 characters and a ref. The model greps the
// page with read_tool_result. Run it with make exercise AGENT=research
// LADDER=offload, or LADDER=offload-hard on the hard questions.
func OffloadLadder(context.Context) (eval.Ladder, func(), error) {
	return offloadLadderOver("research offload", questions)
}

// OffloadHardLadder is OffloadLadder over the hard questions.
func OffloadHardLadder(context.Context) (eval.Ladder, func(), error) {
	return offloadLadderOver("research offload hard", hardQuestions)
}

func offloadLadderOver(name string, qs []question) (eval.Ladder, func(), error) {
	r, err := newRigOver(qs)
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	// Each row builds from the config the ladder started with, so the
	// second differs from the first only in how fetch returns pages.
	var base agent.RunnerConfig
	row := func(cfg agent.RunnerConfig, offload bool) (agent.RunnerConfig, error) {
		cfg, err := r.beforeSubAgents(cfg)
		if err != nil {
			return cfg, err
		}
		return withSubAgents(cfg, r.c, r.st, lowEffortStages(cfg.Provider), offload)
	}
	return eval.Ladder{
		Name: name,
		Steps: []eval.Step{
			{Name: subAgentsStep, Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				base = cfg
				return row(cfg, false)
			}},
			{Name: offloadStep, Configure: func(agent.RunnerConfig) (agent.RunnerConfig, error) {
				return row(base, true)
			}},
		},
		Cases: r.cases,
	}, func() {}, nil
}

// pageTools is a sub-agent's search and fetch over one source. With
// offload, fetch returns whole pages through an OffloadingSource.
func pageTools(c *corpus, st *state, source string, offload bool) (agent.ToolSource, error) {
	if !offload {
		return c.tools(source)
	}
	t, err := c.wholePages(source)
	if err != nil {
		return nil, err
	}
	return agent.NewOffloadingSource(t, st.store(), agent.OffloadConfig{}), nil
}

// caseStore is a tool result store that each case starts empty. A store
// that already holds a page gives a stub with no preview, and so no URL,
// which the citation check needs. One store per agent, cleared per case,
// keeps a page's first fetch in each conversation whole.
type caseStore struct {
	mu sync.Mutex
	s  *agent.InMemoryToolResultStore
}

func (c *caseStore) clear() {
	c.mu.Lock()
	c.s = agent.NewInMemoryToolResultStore()
	c.mu.Unlock()
}

func (c *caseStore) cur() *agent.InMemoryToolResultStore {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.s
}

func (c *caseStore) PutToolResult(ctx context.Context, req agent.PutToolResultRequest) (agent.PutToolResultResponse, error) {
	return c.cur().PutToolResult(ctx, req)
}

func (c *caseStore) GetToolResult(ctx context.Context, req agent.GetToolResultRequest) (agent.GetToolResultResponse, error) {
	return c.cur().GetToolResult(ctx, req)
}
