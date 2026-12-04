// Package store holds the in-process implementations of chakra's storage
// seams: agent.RunStore, agent.ToolResultStore and agent.MemoryStore. None of
// them needs a driver or a server. FileToolResultStore keeps results on disk,
// and the rest keep everything in memory, which suits tests and a single
// process.
//
// The Runner never touches a store. The caller appends each turn's messages to
// a RunStore, and resumes by loading them back as history. For data that has
// to outlive the process, the store/redis and store/gorm modules implement the
// same seams.
package store
