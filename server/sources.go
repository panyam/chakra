package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Source is something a product's session can work on, such as a folder on the
// server's machine. A client picks one by ID and never sends a path, so it
// can't reach a folder the server didn't list. Product.Build turns the picked
// ones into the session's workspace.
type Source struct {
	// ID names the source for good. A session keeps the ids it was created
	// with, and the product must know them after a restart. A folder's
	// absolute path works.
	ID string
	// Name is short and tells the product's sources apart, such as
	// "chakra/main" (host.RootNames).
	Name string
	// Detail is a longer line for a picker, such as the folder's path.
	Detail string
	// Branch is the git branch it is on, or "".
	Branch string
}

// ErrBadSource is a new session asking for a source its product doesn't have,
// or for none when it has several. CreateSession returns InvalidArgument.
var ErrBadSource = errors.New("web: bad source")

// sources is what the product offers now, or nil when there is nothing to
// pick.
func (p Product) sources(ctx context.Context) []Source {
	if p.Sources == nil {
		return nil
	}
	return p.Sources(ctx)
}

// choose resolves the ids a new session asks for, without repeats.
func (p Product) choose(ctx context.Context, ids []string) ([]Source, error) {
	have := p.sources(ctx)
	if len(ids) == 0 {
		switch len(have) {
		case 0:
			return nil, nil
		case 1:
			return have, nil
		}
		return nil, fmt.Errorf("%w: pick one or more of %s", ErrBadSource, sourceNames(have))
	}
	var out []Source
	seen := map[string]bool{}
	for _, id := range ids {
		s, ok := findSource(have, id)
		if !ok {
			return nil, fmt.Errorf("%w: this server has no source %q", ErrBadSource, id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// reopen checks the sources a stored session was created with. A server can
// restart without one of them, and the session then can't open: running it on
// the rest would change what it works on, and running it on all would reach a
// folder the server no longer lists.
func (p Product) reopen(ctx context.Context, stored []Source) ([]Source, error) {
	have := p.sources(ctx)
	if len(stored) == 0 {
		// The product had no sources when the session was created.
		if len(have) > 1 {
			return nil, fmt.Errorf("it was created before this server had several sources (%s), so which one it works on isn't known", sourceNames(have))
		}
		return have, nil
	}
	var gone []string
	for _, s := range stored {
		if _, ok := findSource(have, s.ID); !ok {
			gone = append(gone, s.ID)
		}
	}
	if len(gone) > 0 {
		return nil, fmt.Errorf("it works on %s, which this server no longer lists", strings.Join(gone, " and "))
	}
	return stored, nil
}

func findSource(have []Source, id string) (Source, bool) {
	for _, s := range have {
		if s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}

func sourceIDs(ss []Source) []string {
	var ids []string
	for _, s := range ss {
		ids = append(ids, s.ID)
	}
	return ids
}

func sourceNames(ss []Source) string {
	var names []string
	for _, s := range ss {
		names = append(names, s.Name)
	}
	return strings.Join(names, ", ")
}

// storedSource is a Source in LabelSources. The name is kept so a list can
// show it after the server stops offering the source.
type storedSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func encodeSources(ss []Source) string {
	out := make([]storedSource, len(ss))
	for i, s := range ss {
		out[i] = storedSource{s.ID, s.Name}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func decodeSources(label string) []Source {
	var in []storedSource
	if label == "" || json.Unmarshal([]byte(label), &in) != nil {
		return nil
	}
	var out []Source
	for _, s := range in {
		out = append(out, Source{ID: s.ID, Name: s.Name})
	}
	return out
}
