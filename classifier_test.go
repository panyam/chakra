package agent

import (
	"context"
	"testing"
)

func TestClassificationScoreFindsTheLabel(t *testing.T) {
	c := Classification{{Label: "INJECTION", Score: 0.9}, {Label: "BENIGN", Score: 0.1}}
	if s, ok := c.Score("BENIGN"); !ok || s != 0.1 {
		t.Errorf("Score(BENIGN) = %v, %v; want 0.1, true", s, ok)
	}
	if _, ok := c.Score("toxic"); ok {
		t.Error("Score(toxic) found a label the classification doesn't have")
	}
}

func TestClassifierFuncPassesTheSeam(t *testing.T) {
	var got ClassifySeam
	f := ClassifierFunc(func(_ context.Context, seam ClassifySeam, texts []string) ([]Classification, error) {
		got = seam
		return make([]Classification, len(texts)), nil
	})
	out, err := f.Classify(context.Background(), ClassifyToolResult, []string{"a", "b"})
	if err != nil || len(out) != 2 {
		t.Fatalf("Classify = %v, %v; want two classifications", out, err)
	}
	if got != ClassifyToolResult {
		t.Errorf("seam = %q, want %q", got, ClassifyToolResult)
	}
}
