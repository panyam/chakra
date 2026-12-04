// Package memory gives an agent a working memory over any agent.MemoryStore,
// and puts relevant context in front of the model before each turn.
//
// Source offers the model remember, recall and forget tools, so it keeps its
// own notes through ordinary tool calls. NewRetrievalStage asks a set of
// Retrievers for context before a turn's first model call, trims what they find
// to a token budget, and adds it to that turn's request. Injected context never
// enters the history, so it does not pile up across turns.
//
// Memory is not shared with sub-agents. A child that needs memory gets its own
// store and namespace.
package memory
