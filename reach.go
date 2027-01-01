package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

	// ReadOnly says the call only reads the thing, as cat does. The tool sets
	// it when it is sure. False covers a write, and a call the tool can't
	// judge.
	ReadOnly bool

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

// PathReach reports a path that a call touches. It is inside when it is in one
// of roots, the directories the session was given. A relative path starts at
// the first root, and "~" is the user's home directory.
//
// It follows symlinks as far as the path exists. So a link inside a root that
// points out of it is outside, and ID is the file it points to.
func PathReach(roots []string, path, action string) Reach {
	path = ExpandHome(path)
	if !filepath.IsAbs(path) && len(roots) > 0 {
		path = filepath.Join(roots[0], path)
	}
	r := Reach{Kind: ReachPath, ID: realPath(path), Action: action, Where: ReachOutside}
	for _, root := range roots {
		rel, err := filepath.Rel(realPath(root), r.ID)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			r.Where = ReachInside
			break
		}
	}
	return r
}

// ExpandHome replaces a leading "~" with the user's home directory, as a shell
// does. It returns any other path unchanged, "~name" included.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

// realPath resolves the symlinks in the part of path that exists, and keeps
// the rest.
func realPath(path string) string { return followPath(path, 40) }

// followPath is realPath with a cap on dangling links, which can form a loop.
func followPath(path string, links int) string {
	path = filepath.Clean(path)
	rest := ""
	for probe := path; ; {
		if real, err := filepath.EvalSymlinks(probe); err == nil {
			return filepath.Join(real, rest)
		}
		// A dangling link still says where the call would go.
		if target, err := os.Readlink(probe); err == nil && links > 0 {
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(probe), target)
			}
			return filepath.Join(followPath(target, links-1), rest)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return path
		}
		rest = filepath.Join(filepath.Base(probe), rest)
		probe = parent
	}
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
