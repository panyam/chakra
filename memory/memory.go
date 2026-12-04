package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// Source exposes these reserved tool names so the model can manage its
// own working memory. Working memory is a scratchpad that the model reads and
// writes across turns.
const (
	RememberToolName = "remember"
	RecallToolName   = "recall"
	ForgetToolName   = "forget"
)

// Source is working memory as a ToolSource. It exposes remember,
// recall, and forget tools over a MemoryStore, so the model manages its own
// scratchpad through ordinary tool calls. It is a leaf source like
// FuncSource, not a wrapper like OffloadingSource. A host adds it to its
// MultiSource alongside the server sources.
//
// Summary renders the current scratchpad for optional pre-turn injection.
// The model then knows what it has stored without a recall call every turn.
// Injection is the host's job, through its existing EventInjectionPolicy
// path. Source only supplies the text, so the Runner never changes.
type Source struct {
	store agent.MemoryStore
	fs    *agent.FuncSource
	// nsFn, when set, returns the namespace for each store operation (evaluated
	// per call so it can track the live session id). Nil = the default/global
	// scratchpad, so a host that does not opt into session-scoping is unchanged.
	nsFn func() string
	// recallLimit caps how many notes one recall call returns. Zero means
	// no cap.
	recallLimit int
}

// SourceOption configures a Source.
type SourceOption func(*Source)

// WithNamespaceFunc scopes every memory operation to a namespace, and fn
// returns that namespace at call time. To make working memory per-session,
// pass a func that returns the current session/run id. Omit it for one shared
// scratchpad.
func WithNamespaceFunc(fn func() string) SourceOption {
	return func(m *Source) { m.nsFn = fn }
}

// WithRecallLimit caps the recall tool at n notes per call. A recall with an
// empty query lists the whole store, and a store bigger than the model's
// window would overflow it. Past the cap, the result says more notes exist
// and asks for a query to narrow them. Zero or negative means no cap, the
// default.
func WithRecallLimit(n int) SourceOption {
	return func(m *Source) { m.recallLimit = max(n, 0) }
}

// ns is the current namespace for a store operation.
func (m *Source) ns() string {
	if m.nsFn != nil {
		return m.nsFn()
	}
	return ""
}

type rememberArgs struct {
	// Key is the label to store under. Optional. A stable key lets you
	// update or forget the note later. If omitted, one is assigned.
	Key string `json:"key,omitempty"`
	// Value is the content to remember.
	Value string `json:"value"`
}

type recallArgs struct {
	// Query filters notes by substring of key or value. Omit to list all.
	Query string `json:"query,omitempty"`
}

type forgetArgs struct {
	// Key is the label of the note to delete.
	Key string `json:"key"`
}

// NewSource builds a Source over store and registers its three
// tools. The store is required.
func NewSource(store agent.MemoryStore, opts ...SourceOption) (*Source, error) {
	m := &Source{store: store, fs: agent.NewFuncSource()}
	for _, o := range opts {
		o(m)
	}
	if err := agent.AddFunc(m.fs, RememberToolName,
		"Save a note to your working memory so you can recall it on a later turn. Provide a short key to label it (optional; used to update or forget it later) and the value to store.",
		m.remember); err != nil {
		return nil, err
	}
	if err := agent.AddFunc(m.fs, RecallToolName,
		"Read from your working memory. Optionally pass a query to filter notes by a substring of the key or value; omit it to list everything you have stored.",
		m.recall, agent.ReadOnly()); err != nil {
		return nil, err
	}
	if err := agent.AddFunc(m.fs, ForgetToolName,
		"Delete a note from your working memory by its key.",
		m.forget); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Source) remember(ctx context.Context, in rememberArgs) (string, error) {
	key := strings.TrimSpace(in.Key)
	if key == "" {
		key = "mem-" + randHex(4)
	}
	if _, err := m.store.PutMemory(ctx, agent.PutMemoryRequest{Item: agent.MemoryItem{Key: key, Value: in.Value}, Namespace: m.ns()}); err != nil {
		return "", err
	}
	return "remembered: " + key, nil
}

func (m *Source) recall(ctx context.Context, in recallArgs) (string, error) {
	req := agent.ListMemoriesRequest{Query: in.Query, Namespace: m.ns()}
	if m.recallLimit > 0 {
		// One more than the cap tells a full page from a store with more.
		req.Limit = m.recallLimit + 1
	}
	resp, err := m.store.ListMemories(ctx, req)
	if err != nil {
		return "", err
	}
	if len(resp.Items) == 0 {
		if in.Query == "" {
			return "working memory is empty", nil
		}
		return "no memories match " + in.Query, nil
	}
	items := itemsOf(resp.Items)
	if m.recallLimit > 0 && len(items) > m.recallLimit {
		return renderMemories(items[:m.recallLimit]) + fmt.Sprintf("\n(more notes match than the %d shown. Pass a narrower query to see others.)", m.recallLimit), nil
	}
	return renderMemories(items), nil
}

// itemsOf drops the per-query Score, yielding the bare stored items for
// rendering or recency budgeting.
func itemsOf(sms []agent.ScoredMemory) []agent.MemoryItem {
	items := make([]agent.MemoryItem, len(sms))
	for i, sm := range sms {
		items[i] = sm.Item
	}
	return items
}

func (m *Source) forget(ctx context.Context, in forgetArgs) (string, error) {
	resp, err := m.store.DeleteMemory(ctx, agent.DeleteMemoryRequest{Key: in.Key, Namespace: m.ns()})
	if err != nil {
		return "", err
	}
	if !resp.Deleted {
		return "no memory with key " + in.Key, nil
	}
	return "forgot: " + in.Key, nil
}

// Tools implements ToolSource by delegating to the internal FuncSource.
func (m *Source) Tools(ctx context.Context) ([]core.ToolDef, error) {
	return m.fs.Tools(ctx)
}

// Call implements ToolSource by delegating to the internal FuncSource.
func (m *Source) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	return m.fs.Call(ctx, name, args)
}

// SummaryOptions budgets what Summary renders. Injecting the scratchpad every
// turn is then bounded even if the store grows. Both limits prioritize by
// recency. The newest notes win, because they are the most likely to matter.
// The zero value is unbounded and renders the whole scratchpad. That is
// affordable while working memory is kept small (WithMaxMemories).
// Relevance-based selection, which injects only what matches the current
// turn, is the semantic-recall upgrade and a separate seam.
type SummaryOptions struct {
	// MaxItems caps how many notes are rendered, keeping the newest. Zero
	// means no item cap.
	MaxItems int
	// MaxChars caps the rendered length of the notes, as a cheap token proxy.
	// The fixed header is not counted. Summary drops the oldest kept notes
	// until they fit. Zero means no length cap.
	MaxChars int
}

// Summary renders the current working memory as a block a host can inject as
// a RoleSystem message before a turn, honoring opts as a recency-priority
// budget. It returns "" when memory is empty (or the budget admits nothing)
// so the host injects nothing.
func (m *Source) Summary(ctx context.Context, opts SummaryOptions) (string, error) {
	resp, err := m.store.ListMemories(ctx, agent.ListMemoriesRequest{Namespace: m.ns()})
	if err != nil {
		return "", err
	}
	items := budgetMemories(itemsOf(resp.Items), opts)
	if len(items) == 0 {
		return "", nil
	}
	return "Working memory (notes you saved earlier):\n" + renderMemories(items), nil
}

// defaultRecallTopK bounds a relevance recall when RecallOptions.TopK is unset.
const defaultRecallTopK = 5

// RecallOptions bounds a pre-turn relevance recall (RecallRelevant).
type RecallOptions struct {
	// TopK caps how many of the most-relevant notes are returned. Zero uses
	// 5.
	TopK int
	// MinScore drops notes scoring below it. It is the poison guard. With a
	// semantic store every note gets some cosine score. Without a floor, a
	// low-TopK recall would inject the least-irrelevant notes even when
	// nothing is actually relevant. Zero means no floor (keep all TopK).
	//
	// The threshold is not portable across backends, because ScoredMemory.Score
	// shares a direction but not a scale. Ranking stores score on a cosine
	// scale, and a floor discriminates there. The in-memory default and Redis
	// are matching stores. They return a flat 1 for every match, so any floor
	// at or below 1 keeps everything and the guard is inert. That failure is
	// safe, because it means no filtering rather than wrong filtering. But a
	// value tuned against a semantic store does nothing after a swap to a
	// substring one. Tune it against the backend actually in use.
	MinScore float64
	// ByDate lists the kept notes oldest first, by CreatedAt, in place of
	// rank order. Two notes that disagree then appear in the order they
	// were written, so the newer one comes last. Notes with the same
	// CreatedAt keep their rank order.
	ByDate bool
}

// RecallRelevant queries the store for notes relevant to query and renders
// them as a block a host can inject as a RoleSystem message before a turn.
// Summary is ambient and recency-budgeted, and it covers the whole scratchpad.
// RecallRelevant targets the current turn instead. It surfaces what matters
// for what the user just said. The store's relevance ranking does the work, by
// cosine for a semantic store and by substring for the default. So
// RecallRelevant is backend-agnostic. It returns "" when the query is empty or
// nothing clears MinScore.
func (m *Source) RecallRelevant(ctx context.Context, query string, opts RecallOptions) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", nil
	}
	topK := opts.TopK
	if topK <= 0 {
		topK = defaultRecallTopK
	}
	resp, err := m.store.ListMemories(ctx, agent.ListMemoriesRequest{Query: query, Limit: topK, Namespace: m.ns()})
	if err != nil {
		return "", err
	}
	kept := make([]agent.MemoryItem, 0, len(resp.Items))
	for _, sm := range resp.Items {
		if sm.Score < opts.MinScore {
			continue
		}
		kept = append(kept, sm.Item)
	}
	if len(kept) == 0 {
		return "", nil
	}
	if opts.ByDate {
		slices.SortStableFunc(kept, func(a, b agent.MemoryItem) int { return a.CreatedAt.Compare(b.CreatedAt) })
		return "Relevant to the current message (from your memory, oldest first):\n" + renderMemories(kept), nil
	}
	return "Relevant to the current message (from your memory):\n" + renderMemories(kept), nil
}

// budgetMemories trims items (oldest-first) to opts, keeping the newest that
// fit. MaxItems keeps the last N; MaxChars then drops from the front (oldest)
// until the rendered length is within budget. The kept notes keep their
// chronological order for readability.
func budgetMemories(items []agent.MemoryItem, opts SummaryOptions) []agent.MemoryItem {
	if opts.MaxItems > 0 && len(items) > opts.MaxItems {
		items = items[len(items)-opts.MaxItems:]
	}
	if opts.MaxChars > 0 {
		for len(items) > 0 && len(renderMemories(items)) > opts.MaxChars {
			items = items[1:]
		}
	}
	return items
}

func renderMemories(items []agent.MemoryItem) string {
	var b strings.Builder
	for i, it := range items {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("- ")
		b.WriteString(it.Key)
		b.WriteString(": ")
		b.WriteString(it.Value)
	}
	return b.String()
}

func randHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
