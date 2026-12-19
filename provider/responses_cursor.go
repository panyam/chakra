package provider

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"sync"

	agent "github.com/panyam/chakra"
)

// cursorKey hashes the parts of a history the model sees: role, text, the
// tool call a result answers, and each call's id, name and arguments.
// Timestamp is session metadata and is left out, so a history read back from
// a RunStore hashes the same as the one in memory.
func cursorKey(msgs []agent.Message) [32]byte {
	h := sha256.New()
	count := func(n int) {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		h.Write(b[:])
	}
	field := func(s string) {
		count(len(s))
		h.Write([]byte(s))
	}
	for _, m := range msgs {
		field(string(m.Role))
		field(m.Text)
		field(m.ToolCallID)
		count(len(m.ToolCalls))
		for _, tc := range m.ToolCalls {
			field(tc.ID)
			field(tc.Name)
			field(string(tc.Args.Raw()))
		}
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// cursorCache is a bounded LRU from history hash to response id.
type cursorCache struct {
	mu    sync.Mutex
	max   int
	order *list.List
	byKey map[[32]byte]*list.Element
}

type cursorEntry struct {
	key [32]byte
	id  string
}

func newCursorCache(max int) *cursorCache {
	return &cursorCache{max: max, order: list.New(), byKey: map[[32]byte]*list.Element{}}
}

func (c *cursorCache) get(k [32]byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byKey[k]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(e)
	return e.Value.(*cursorEntry).id, true
}

func (c *cursorCache) put(k [32]byte, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byKey[k]; ok {
		e.Value.(*cursorEntry).id = id
		c.order.MoveToFront(e)
		return
	}
	c.byKey[k] = c.order.PushFront(&cursorEntry{key: k, id: id})
	for c.order.Len() > c.max {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.byKey, last.Value.(*cursorEntry).key)
	}
}

func (c *cursorCache) drop(k [32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byKey[k]; ok {
		c.order.Remove(e)
		delete(c.byKey, k)
	}
}

func (c *cursorCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// maxReasoning bounds the tool calls whose reasoning one provider keeps. A
// call evicted early goes back without its reasoning.
const maxReasoning = 4096

// reasoningItems maps a tool call id to the reasoning items before it,
// forgetting the oldest past maxReasoning. Safe for concurrent use.
type reasoningItems struct {
	mu    sync.Mutex
	byID  map[string][]json.RawMessage
	order []string
}

func (r *reasoningItems) put(id string, items []json.RawMessage) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string][]json.RawMessage)
	}
	if _, ok := r.byID[id]; !ok {
		r.order = append(r.order, id)
	}
	r.byID[id] = items
	if len(r.order) > maxReasoning {
		delete(r.byID, r.order[0])
		r.order = r.order[1:]
	}
}

func (r *reasoningItems) get(id string) []json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byID[id]
}
