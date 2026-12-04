package agent

import (
	"testing"
)

func TestCosine(t *testing.T) {
	if got := (Embedding{1, 0}).Cosine(Embedding{1, 0}); got != 1 {
		t.Fatalf("identical vectors = %v, want 1", got)
	}
	if got := (Embedding{1, 0}).Cosine(Embedding{0, 1}); got != 0 {
		t.Fatalf("orthogonal vectors = %v, want 0", got)
	}
	// mismatched length and zero vectors degrade to 0, never error
	if got := (Embedding{1, 2, 3}).Cosine(Embedding{1, 2}); got != 0 {
		t.Fatalf("mismatched length = %v, want 0", got)
	}
	if got := (Embedding{0, 0}).Cosine(Embedding{1, 1}); got != 0 {
		t.Fatalf("zero vector = %v, want 0", got)
	}
}
