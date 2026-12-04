package agent

import (
	"context"
	"time"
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
