package agent

import (
	"context"
	"math"
)

// Embedding is a dense vector produced by an Embedder. It is a defined type,
// not a bare []float32, so the comparison is a method on it and signatures
// read in domain terms. Every Embedding from one Embedder has the same
// dimensionality. Comparing embeddings from different Embedders is
// meaningless.
type Embedding []float32

// Cosine returns the cosine of the angle between a and b, in [-1, 1], where 1
// means the same direction. It returns 0 when either vector is zero or the
// lengths differ. A degenerate comparison ranks last instead of erroring, so
// a recall query never fails on a malformed vector.
func (a Embedding) Cosine(b Embedding) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// Embedder turns text into Embeddings, so memory can be recalled by semantic
// similarity instead of substring match. It is the sibling of Provider. It is
// an independently swappable seam, such as a hosted API, a local model, or a
// stub. The rest of the agent depends on it only through this interface.
//
// Embed returns exactly one Embedding per input text, in the same order. A
// store must be built and queried with the same Embedder.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([]Embedding, error)
}
