package chakratest

import (
	"context"
	"testing"
)

func TestStubEmbedderDeterministicAndMeaningful(t *testing.T) {
	e := StubEmbedder{}
	ctx := context.Background()

	// deterministic: same text -> same vector, fixed dimension
	a, _ := e.Embed(ctx, []string{"the quick brown fox"})
	b, _ := e.Embed(ctx, []string{"the quick brown fox"})
	if len(a[0]) != DefaultStubEmbedderDim {
		t.Fatalf("dim = %d, want %d", len(a[0]), DefaultStubEmbedderDim)
	}
	if a[0].Cosine(b[0]) != 1 {
		t.Fatal("same text should embed identically")
	}

	// meaningful: shared words -> higher similarity than disjoint words
	vecs, _ := e.Embed(ctx, []string{
		"my favorite programming language",
		"the programming language i use",
		"my dog is a border collie",
	})
	shared := vecs[0].Cosine(vecs[1])
	disjoint := vecs[0].Cosine(vecs[2])
	if shared <= disjoint {
		t.Fatalf("shared-word similarity %.3f should exceed disjoint %.3f", shared, disjoint)
	}
}
