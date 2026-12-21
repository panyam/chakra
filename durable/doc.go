// Package durable runs workflows that survive a restart.
//
// A workflow is Go code that calls steps. Each step's result goes into a
// journal before the step returns. After a restart the workflow runs again
// from the top, and each finished step returns its recorded result instead of
// running. Temporal, DBOS and Restate use the same model.
//
// The journal holds names and results, never code. The program that resumes a
// workflow registers the same workflow and step-kind names at startup, and the
// engine looks them up there. Code that an agent writes, such as a script, is
// data in a step's input and runs outside this process.
//
// Constraint A8 in CONSTRAINTS.md sets the limits: steps written in Go, or a
// graph of steps as data with no cycles. No conditional edges, no workflow
// language, and no automatic chain of compensations (A11).
package durable

import "fmt"

func errBadSeq(id string, want, got int) error {
	return fmt.Errorf("durable: journal %q: entry has seq %d, want %d", id, got, want)
}
