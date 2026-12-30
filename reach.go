package agent

import (
	"context"
	"slices"
)

// Reach is one thing a tool call touches: a file, a document, a ticket. The
// tool that owns the call reports it from the call's arguments, and a
// PolicyDecider reads it on PolicyRequest.Reaches (#737).
//
// Say the user opened a session on one project folder, and the model calls
// read_file on ~/.zshrc. The file tool reports a path outside the session.
// A policy can then allow that read, ask the user, or refuse it, and it can
// tell who is asking. The report is plain code. No model takes part in it.
type Reach struct {
	// Kind says what sort of thing it is, such as ReachPath or "ticket". A
	// tool may use any word its policies know.
	Kind string

	// ID identifies the thing within its kind. A path is absolute, with its
	// symlinks resolved. It is empty when Where is ReachUnknown.
	ID string

	// Action is what the call does with it, in a word, such as "read". A
	// shell command's action is the program, such as "cat".
	Action string

	// Where says whether the session was given this thing.
	Where ReachWhere

	// Note says why a tool can't tell, for a ReachUnknown entry. The user
	// may read it in a question.
	Note string
}

// ReachPath is the Kind of a file or a directory.
const ReachPath = "path"

// ReachWhere says whether a session was given a thing.
type ReachWhere string

const (
	// ReachInside is something the session was given, such as a file in its
	// workspace.
	ReachInside ReachWhere = "inside"
	// ReachOutside is something it was not given.
	ReachOutside ReachWhere = "outside"
	// ReachUnknown means the tool can't tell what the call touches, as with
	// a script passed to python3 -c.
	ReachUnknown ReachWhere = "unknown"
)

// String describes r for a question or a log line.
func (r Reach) String() string {
	if r.Where == ReachUnknown {
		if r.Note == "" {
			return "can't tell what this reaches"
		}
		return "can't tell what this reaches: " + r.Note
	}
	s := r.Kind + " " + r.ID
	if r.Action != "" {
		s = r.Action + " " + s
	}
	if r.Where == ReachOutside {
		s += ", outside this session"
	}
	return s
}

// ReachFunc reports what one call touches. It returns nil for a call to a
// tool it doesn't know. It runs before the call, on the arguments as they
// will execute, and must not change anything.
//
// A report covers what the arguments show. "go test ./..." can read any file
// the process can, and no report says so. A sandbox has to stop such a read.
type ReachFunc func(ctx context.Context, info ToolCallInfo) []Reach

// CombineReach joins the reports of several ReachFuncs, in order. Nil entries
// are skipped.
func CombineReach(fns ...ReachFunc) ReachFunc {
	return func(ctx context.Context, info ToolCallInfo) []Reach {
		var out []Reach
		for _, fn := range fns {
			if fn != nil {
				out = append(out, fn(ctx, info)...)
			}
		}
		return out
	}
}

type allowedReachKey struct{}

// withAllowedReach marks what the policy gate let this call touch.
func withAllowedReach(ctx context.Context, reaches []Reach) context.Context {
	return context.WithValue(ctx, allowedReachKey{}, reaches)
}

// ReachAllowed reports whether a policy gate let the current call touch r. A
// tool that refuses anything outside the session calls it before refusing.
// Kind, ID and Action must all match what the tool's ReachFunc reported. With
// no policy gate, or outside a tool call, it is false.
func ReachAllowed(ctx context.Context, r Reach) bool {
	allowed, _ := ctx.Value(allowedReachKey{}).([]Reach)
	return slices.ContainsFunc(allowed, func(a Reach) bool {
		return a.Where != ReachUnknown && a.Kind == r.Kind && a.ID == r.ID && a.Action == r.Action
	})
}
