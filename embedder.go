package agent

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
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

// DefaultStubEmbedderDim is the vector width StubEmbedder uses when its Dim
// is unset.
const DefaultStubEmbedderDim = 64

// StubEmbedder is a deterministic, dependency-free Embedder for tests. It
// projects each text into a fixed-width bag-of-words vector, and hashes each
// lowercased token into a bucket. So texts that share words produce similar
// vectors, and Embedding.Cosine is meaningful. It needs no model and no
// network, and it is stable across runs. It is the embedding counterpart of
// StubProvider.
type StubEmbedder struct {
	// Dim is the vector width. Zero uses DefaultStubEmbedderDim.
	Dim int
}

// Embed implements Embedder.
func (e StubEmbedder) Embed(ctx context.Context, texts []string) ([]Embedding, error) {
	dim := e.Dim
	if dim <= 0 {
		dim = DefaultStubEmbedderDim
	}
	out := make([]Embedding, len(texts))
	for i, t := range texts {
		vec := make(Embedding, dim)
		for _, tok := range strings.Fields(strings.ToLower(t)) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(tok))
			vec[h.Sum32()%uint32(dim)]++
		}
		out[i] = vec
	}
	return out, nil
}
