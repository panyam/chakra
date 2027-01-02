package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/panyam/mcpkit/core"
)

// Everyone in Document.Readers lets anyone read the document, signed in or
// not.
const Everyone = "*"

// Document is one text that NewInMemoryRetriever searches.
type Document struct {
	// Source and Text become the Snippet's.
	Source string
	Text   string
	// Readers lists who may read the document, each as core.PrincipalFor
	// returns it: "maya", or "acme/maya" for a person in tenant acme. Use
	// Everyone for a public document.
	Readers []string
}

func (d Document) readableBy(who string) bool {
	return slices.ContainsFunc(d.Readers, func(r string) bool { return r == Everyone || who != "" && r == who })
}

// NewInMemoryRetriever searches docs for the words of the task, and returns
// only what RetrievalQuery.Principal may read. With no principal it returns
// only documents for Everyone. It checks readers before anything else, so a
// document the person can't read takes none of the token budget and never
// shows in EventRetrieved.
//
// A snippet's score is the share of the task's words that the document has,
// from just above 0 to 1. A document with none of them is left out. Each call
// reads every document, which suits tests and small sets.
//
// A document with no readers is an error, since a forgotten list would
// otherwise hide the document or show it to everyone without a word. The
// documents are copied, so later changes to docs have no effect.
func NewInMemoryRetriever(name string, docs []Document) (Retriever, error) {
	docs = slices.Clone(docs)
	words := make([]map[string]bool, len(docs))
	for i := range docs {
		d := &docs[i]
		if len(d.Readers) == 0 || slices.Contains(d.Readers, "") {
			return nil, fmt.Errorf("memory: document %q has no readers or an empty one: list who may read it, or memory.Everyone", d.Source)
		}
		d.Readers = slices.Clone(d.Readers)
		words[i] = wordSet(d.Text)
	}
	return NewRetriever(name, func(_ context.Context, q RetrievalQuery) ([]Snippet, error) {
		who, task := core.PrincipalFor(q.Principal), wordSet(q.Task)
		var out []Snippet
		for i, d := range docs {
			if !d.readableBy(who) {
				continue
			}
			shared := 0
			for w := range task {
				if words[i][w] {
					shared++
				}
			}
			if shared > 0 {
				out = append(out, Snippet{Source: d.Source, Text: d.Text, Score: float64(shared) / float64(len(task))})
			}
		}
		return out, nil
	}), nil
}

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		set[w] = true
	}
	return set
}
