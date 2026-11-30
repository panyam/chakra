package agent

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panyam/mcpkit/core"
)

// MemorySource exposes these reserved tool names so the model can manage its
// own working memory. Working memory is a scratchpad that the model reads and
// writes across turns.
const (
	RememberToolName = "remember"
	RecallToolName   = "recall"
	ForgetToolName   = "forget"
)

// MemoryItem is one note in working memory. It is a short labeled value, and
// the model chose to keep it. Key is the label that recalls or forgets it,
// chosen by the model or auto-assigned. Value is the content. CreatedAt is
// when it was stored, and it is used only for stable ordering in listings and
// the summary.
type MemoryItem struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	CreatedAt time.Time `json:"createdAt,omitzero"`
}

// MemoryStore is the persistence seam for working memory. It pairs with the
// agent-only MemorySource, which provides the model-facing tools. So it lives
// here and takes and returns MemoryItem. The A6 rationale matches
// ToolResultStore and RunStore. A model-facing type keeps the seam out of
// mcpkit's stores/.
//
// API shape follows the gRPC-style convention in mcpkit's
// experimental/ext/events/STORAGE_SEAMS.md, Method(ctx, req) (resp, error). App-state is on the response, and error
// is reserved for storage-layer faults. In particular, forgetting an
// unknown key is app-state (Deleted=false), never an error. The model may
// forget a key it never stored, and that is a normal "nothing to do"
// answer, not a failure.
//
// ListMemories takes an optional Query. The contract is loose on purpose. A
// store returns the items relevant to Query, or all items when Query is
// empty. The in-memory default interprets relevance as a substring match. A
// future semantic backend (issue 940) can interpret the same Query as a
// similarity search, and the model's tool surface does not change.
type MemoryStore interface {
	// PutMemory upserts an item by Key. Storing an existing Key overwrites
	// its Value and keeps its original listing position, so an update does
	// not reorder the scratchpad.
	PutMemory(ctx context.Context, req PutMemoryRequest) (PutMemoryResponse, error)

	// ListMemories returns items relevant to req.Query (all items when
	// Query is empty), most-relevant first, capped at req.Limit. Each
	// implementation decides how to judge relevance. The substring default
	// filters and returns Score 1. A semantic store ranks by embedding
	// similarity. A pgvector backend does ANN. The contract is the same for
	// all of them: ranked, scored, top-k. So recall never branches on the
	// backend.
	ListMemories(ctx context.Context, req ListMemoriesRequest) (ListMemoriesResponse, error)

	// DeleteMemory removes an item by Key. Deleted reports whether a
	// matching item existed. An unknown Key is Deleted=false, not an error.
	DeleteMemory(ctx context.Context, req DeleteMemoryRequest) (DeleteMemoryResponse, error)
}

// PutMemoryRequest carries the item to store. A zero CreatedAt is stamped
// with the store clock at Put time. A caller-set value wins, mirroring
// Message.Timestamp. Namespace scopes the item to one independent scratchpad,
// such as a session id or a user id. Empty is the default/global scratchpad.
// Namespace is the per-request session-scope seam (issue 1003). A caller that
// never sets it gets the single shared scratchpad, unchanged.
type PutMemoryRequest struct {
	Item      MemoryItem
	Namespace string
}

// PutMemoryResponse is empty today. It exists so the method can grow
// app-state without a signature break, per the gRPC-style convention.
type PutMemoryResponse struct{}

// ListMemoriesRequest filters by Query (empty means all) and caps the result
// at Limit (0 means no cap). Limit is the k of a top-k recall. Namespace scopes
// the listing to one scratchpad (empty = the default/global scratchpad). Recall
// never crosses namespaces.
type ListMemoriesRequest struct {
	Query     string
	Limit     int
	Namespace string
}

// ListMemoriesResponse carries the matching items, most-relevant first.
type ListMemoriesResponse struct {
	Items []ScoredMemory
}

// ScoredMemory pairs a stored MemoryItem with its per-query relevance Score.
// Score is a property of the QUERY, not of the stored fact. The same item
// scores differently against different queries. So Score lives here on the
// result and not on MemoryItem, and MemoryItem is still the durable,
// query-independent fact. A future ranking/reranker stage can add per-signal
// provenance (similarity vs recency vs importance) here without touching the
// store or the item.
//
// Direction is contractual and scale is not. Higher always means more
// relevant, in every backend: the semantic stores report cosine similarity,
// and the pgvector backend converts distance with 1 - (embedding <=> query)
// specifically so it agrees. The range varies by backend. The in-memory default
// and Redis are matching stores. They report a flat 1 for every hit, because
// they have no graded notion of relevance. Every store reports 0 on the "list
// everything" path, where there is no query to rank against.
//
// So Score is safe to sort and compare within one response, and unsafe to
// compare across backends or to threshold with a constant tuned elsewhere.
// RecallOptions.MinScore is the only in-tree threshold on it.
type ScoredMemory struct {
	Item  MemoryItem
	Score float64
}

// DeleteMemoryRequest identifies the item to forget by Key, within Namespace
// (empty = the default/global scratchpad).
type DeleteMemoryRequest struct {
	Key       string
	Namespace string
}

// DeleteMemoryResponse reports whether an item was actually removed.
type DeleteMemoryResponse struct {
	Deleted bool
}

// InMemoryMemoryStore is the default MemoryStore: a mutex-guarded map with
// stable insertion ordering, safe for concurrent use. Nothing survives
// process exit. A durable, session-scoped backend is a sibling-module
// follow-up, like the ToolResultStore redis/gorm arc. An optional entry cap
// (WithMaxMemories) evicts the oldest item when exceeded.
type InMemoryMemoryStore struct {
	mu sync.Mutex
	// ns partitions the store by namespace (the request's Namespace; "" is the
	// default scratchpad), so recall never crosses namespaces. maxEntries caps
	// each namespace independently.
	ns         map[string]*nsMemory
	maxEntries int
}

// nsMemory is one namespace's scratchpad. order tracks insertion order so
// listings and the summary are deterministic regardless of CreatedAt tie-breaks
// (front is oldest).
type nsMemory struct {
	items map[string]MemoryItem
	order *list.List
	elems map[string]*list.Element
}

func newNSMemory() *nsMemory {
	return &nsMemory{items: map[string]MemoryItem{}, order: list.New(), elems: map[string]*list.Element{}}
}

// MemoryStoreOption configures an InMemoryMemoryStore.
type MemoryStoreOption func(*InMemoryMemoryStore)

// WithMaxMemories caps the store at n items, evicting the oldest when a Put
// of a new key would exceed n. Zero or negative means unbounded (the
// default).
func WithMaxMemories(n int) MemoryStoreOption {
	return func(s *InMemoryMemoryStore) {
		if n > 0 {
			s.maxEntries = n
		}
	}
}

// NewInMemoryMemoryStore returns an empty in-memory store.
func NewInMemoryMemoryStore(opts ...MemoryStoreOption) *InMemoryMemoryStore {
	s := &InMemoryMemoryStore{ns: map[string]*nsMemory{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

// bucket returns the sub-store for a namespace, creating it on first use. The
// caller holds s.mu.
func (s *InMemoryMemoryStore) bucket(ns string) *nsMemory {
	m := s.ns[ns]
	if m == nil {
		m = newNSMemory()
		s.ns[ns] = m
	}
	return m
}

// PutMemory implements MemoryStore.
func (s *InMemoryMemoryStore) PutMemory(ctx context.Context, req PutMemoryRequest) (PutMemoryResponse, error) {
	item := req.Item
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	if _, exists := m.items[item.Key]; !exists {
		m.elems[item.Key] = m.order.PushBack(item.Key)
		for s.maxEntries > 0 && m.order.Len() > s.maxEntries {
			oldest := m.order.Front()
			key := oldest.Value.(string)
			m.order.Remove(oldest)
			delete(m.elems, key)
			delete(m.items, key)
		}
	}
	m.items[item.Key] = item
	return PutMemoryResponse{}, nil
}

// ListMemories implements MemoryStore. It matches a substring of key or value
// (case-insensitive) and lists oldest first. Each match scores 1, because the
// substring store has no graded relevance. Limit caps the count.
func (s *InMemoryMemoryStore) ListMemories(ctx context.Context, req ListMemoriesRequest) (ListMemoriesResponse, error) {
	q := strings.ToLower(req.Query)
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	var out []ScoredMemory
	for e := m.order.Front(); e != nil; e = e.Next() {
		if req.Limit > 0 && len(out) >= req.Limit {
			break
		}
		item := m.items[e.Value.(string)]
		if q == "" || strings.Contains(strings.ToLower(item.Key), q) || strings.Contains(strings.ToLower(item.Value), q) {
			out = append(out, ScoredMemory{Item: item, Score: 1})
		}
	}
	return ListMemoriesResponse{Items: out}, nil
}

// DeleteMemory implements MemoryStore.
func (s *InMemoryMemoryStore) DeleteMemory(ctx context.Context, req DeleteMemoryRequest) (DeleteMemoryResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.bucket(req.Namespace)
	if _, ok := m.items[req.Key]; !ok {
		return DeleteMemoryResponse{Deleted: false}, nil
	}
	delete(m.items, req.Key)
	if e, ok := m.elems[req.Key]; ok {
		m.order.Remove(e)
		delete(m.elems, req.Key)
	}
	return DeleteMemoryResponse{Deleted: true}, nil
}

// MemorySource is working memory as a ToolSource. It exposes remember,
// recall, and forget tools over a MemoryStore, so the model manages its own
// scratchpad through ordinary tool calls. It is a leaf source like
// FuncSource, not a wrapper like OffloadingSource. A host adds it to its
// MultiSource alongside the server sources.
//
// Summary renders the current scratchpad for optional pre-turn injection.
// The model then knows what it has stored without a recall call every turn.
// Injection is the host's job, through its existing EventInjectionPolicy
// path. MemorySource only supplies the text, so the Runner never changes.
type MemorySource struct {
	store MemoryStore
	fs    *FuncSource
	// nsFn, when set, returns the namespace for each store operation (evaluated
	// per call so it can track the live session id). Nil = the default/global
	// scratchpad, so a host that does not opt into session-scoping is unchanged.
	nsFn func() string
	// recallLimit caps how many notes the recall tool lists.
	recallLimit int
}

// defaultRecallLimit is how many notes the recall tool lists when neither
// the call nor WithRecallLimit says.
const defaultRecallLimit = 50

// WithRecallLimit sets how many notes the recall tool lists when the model
// passes no limit of its own. The default is 50. An empty query lists the
// whole store, and a small window can't hold a big one (#408). recall then
// says how many it left out, so the model can narrow the query.
func WithRecallLimit(n int) MemorySourceOption {
	return func(m *MemorySource) { m.recallLimit = n }
}

// MemorySourceOption configures a MemorySource.
type MemorySourceOption func(*MemorySource)

// WithMemoryNamespaceFunc scopes every memory operation to a namespace, and fn
// returns that namespace at call time. To make working memory per-session,
// pass a func that returns the current session/run id. Omit it for one shared
// scratchpad.
func WithMemoryNamespaceFunc(fn func() string) MemorySourceOption {
	return func(m *MemorySource) { m.nsFn = fn }
}

// ns is the current namespace for a store operation.
func (m *MemorySource) ns() string {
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
	// Limit is the most notes to list.
	Limit int `json:"limit,omitempty" jsonschema:"The most notes to list. Omit for the default."`
}

type forgetArgs struct {
	// Key is the label of the note to delete.
	Key string `json:"key"`
}

// NewMemorySource builds a MemorySource over store and registers its three
// tools. The store is required.
func NewMemorySource(store MemoryStore, opts ...MemorySourceOption) (*MemorySource, error) {
	m := &MemorySource{store: store, fs: NewFuncSource(), recallLimit: defaultRecallLimit}
	for _, o := range opts {
		o(m)
	}
	if err := AddFunc(m.fs, RememberToolName,
		"Save a note to your working memory so you can recall it on a later turn. Provide a short key to label it (optional; used to update or forget it later) and the value to store.",
		m.remember); err != nil {
		return nil, err
	}
	if err := AddFunc(m.fs, RecallToolName,
		"Read from your working memory. Optionally pass a query to filter notes by a substring of the key or value; omit it to list what you have stored. A long list is cut at a limit, and says how many notes it left out.",
		m.recall, ReadOnly()); err != nil {
		return nil, err
	}
	if err := AddFunc(m.fs, ForgetToolName,
		"Delete a note from your working memory by its key.",
		m.forget); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *MemorySource) remember(ctx context.Context, in rememberArgs) (string, error) {
	key := strings.TrimSpace(in.Key)
	if key == "" {
		key = "mem-" + randHex(4)
	}
	if _, err := m.store.PutMemory(ctx, PutMemoryRequest{Item: MemoryItem{Key: key, Value: in.Value}, Namespace: m.ns()}); err != nil {
		return "", err
	}
	return "remembered: " + key, nil
}

func (m *MemorySource) recall(ctx context.Context, in recallArgs) (string, error) {
	resp, err := m.store.ListMemories(ctx, ListMemoriesRequest{Query: in.Query, Namespace: m.ns()})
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
	limit := in.Limit
	if limit <= 0 {
		limit = m.recallLimit
	}
	if limit <= 0 || len(items) <= limit {
		return renderMemories(items), nil
	}
	return renderMemories(items[:limit]) + fmt.Sprintf("\n(%d more. Pass a query to narrow the list, or a larger limit.)", len(items)-limit), nil
}

// itemsOf drops the per-query Score, yielding the bare stored items for
// rendering or recency budgeting.
func itemsOf(sms []ScoredMemory) []MemoryItem {
	items := make([]MemoryItem, len(sms))
	for i, sm := range sms {
		items[i] = sm.Item
	}
	return items
}

func (m *MemorySource) forget(ctx context.Context, in forgetArgs) (string, error) {
	resp, err := m.store.DeleteMemory(ctx, DeleteMemoryRequest{Key: in.Key, Namespace: m.ns()})
	if err != nil {
		return "", err
	}
	if !resp.Deleted {
		return "no memory with key " + in.Key, nil
	}
	return "forgot: " + in.Key, nil
}

// Tools implements ToolSource by delegating to the internal FuncSource.
func (m *MemorySource) Tools(ctx context.Context) ([]core.ToolDef, error) {
	return m.fs.Tools(ctx)
}

// Call implements ToolSource by delegating to the internal FuncSource.
func (m *MemorySource) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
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
func (m *MemorySource) Summary(ctx context.Context, opts SummaryOptions) (string, error) {
	resp, err := m.store.ListMemories(ctx, ListMemoriesRequest{Namespace: m.ns()})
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

	// ByDate lists the kept notes oldest first by CreatedAt, rather than by
	// rank. A note that replaces an older one then comes after it, which a
	// model reading "the newer one holds" needs (#408). Notes with the same
	// CreatedAt keep their rank order.
	ByDate bool

	// Heading is the block's first line. Empty uses "Relevant to the current
	// message (from your memory):".
	Heading string
}

// RecallRelevant queries the store for notes relevant to query and renders
// them as a block a host can inject as a RoleSystem message before a turn.
// Summary is ambient and recency-budgeted, and it covers the whole scratchpad.
// RecallRelevant targets the current turn instead. It surfaces what matters
// for what the user just said. The store's relevance ranking does the work, by
// cosine for a semantic store and by substring for the default. So
// RecallRelevant is backend-agnostic. It returns "" when the query is empty or
// nothing clears MinScore.
func (m *MemorySource) RecallRelevant(ctx context.Context, query string, opts RecallOptions) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", nil
	}
	topK := opts.TopK
	if topK <= 0 {
		topK = defaultRecallTopK
	}
	resp, err := m.store.ListMemories(ctx, ListMemoriesRequest{Query: query, Limit: topK, Namespace: m.ns()})
	if err != nil {
		return "", err
	}
	kept := make([]MemoryItem, 0, len(resp.Items))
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
		slices.SortStableFunc(kept, func(a, b MemoryItem) int { return a.CreatedAt.Compare(b.CreatedAt) })
	}
	heading := opts.Heading
	if heading == "" {
		heading = "Relevant to the current message (from your memory):"
	}
	return heading + "\n" + renderMemories(kept), nil
}

// budgetMemories trims items (oldest-first) to opts, keeping the newest that
// fit. MaxItems keeps the last N; MaxChars then drops from the front (oldest)
// until the rendered length is within budget. The kept notes keep their
// chronological order for readability.
func budgetMemories(items []MemoryItem, opts SummaryOptions) []MemoryItem {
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

func renderMemories(items []MemoryItem) string {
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
