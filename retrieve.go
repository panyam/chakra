package agent

// RetrievalInfo is what a retrieval stage did, on EventRetrieved.
type RetrievalInfo struct {
	// Block is the text the stage injected, as the model reads it. Empty
	// means nothing went in. Imagine a host whose own turn stage rebuilds the
	// messages on every step, or that sends the turn's history to a vote. The
	// block lives only in the stage's insert, so the rebuild drops it. The
	// host reads it here and puts it back (#320). It is up to Budget tokens,
	// so a RunStore's event log grows by that much a turn.
	Block string `json:"block,omitempty"`
	// Budget is the stage's token budget, and Tokens is what the injected
	// snippets used of it.
	Budget int `json:"budget"`
	Tokens int `json:"tokens"`
	// Injected lists the snippets that went in, in the order the model sees
	// them.
	Injected []RetrievedSnippet `json:"injected,omitempty"`
	// Dropped lists the snippets that didn't fit the budget.
	Dropped []RetrievedSnippet `json:"dropped,omitempty"`
	// Failed lists the retrievers that returned an error.
	Failed []RetrievalFailure `json:"failed,omitempty"`
}

// RetrievedSnippet records one snippet in RetrievalInfo.
type RetrievedSnippet struct {
	Retriever string  `json:"retriever"`
	Source    string  `json:"source"`
	Score     float64 `json:"score"`
	Tokens    int     `json:"tokens"`
}

// RetrievalFailure records a retriever that returned an error.
type RetrievalFailure struct {
	Retriever string `json:"retriever"`
	Error     string `json:"error"`
}
