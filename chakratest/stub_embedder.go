package chakratest

import (
	"context"
	"hash/fnv"
	"strings"

	agent "github.com/panyam/chakra"
)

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
func (e StubEmbedder) Embed(ctx context.Context, texts []string) ([]agent.Embedding, error) {
	dim := e.Dim
	if dim <= 0 {
		dim = DefaultStubEmbedderDim
	}
	out := make([]agent.Embedding, len(texts))
	for i, t := range texts {
		vec := make(agent.Embedding, dim)
		for _, tok := range strings.Fields(strings.ToLower(t)) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(tok))
			vec[h.Sum32()%uint32(dim)]++
		}
		out[i] = vec
	}
	return out, nil
}
