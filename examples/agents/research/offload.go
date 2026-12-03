package research

import (
	"context"
	"sync"

	"github.com/panyam/chakra"
)

// pageTools is a sub-agent's search and fetch over one source. fetch
// returns whole pages through an OffloadingSource.
func pageTools(c *corpus, st *state, source string) (agent.ToolSource, error) {
	t, err := c.wholePages(source)
	if err != nil {
		return nil, err
	}
	return agent.NewOffloadingSource(t, st.store(), agent.OffloadConfig{}), nil
}

// caseStore is a tool result store that each case starts empty, so one
// case's pages don't show up in the next as "identical to an earlier
// result".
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
