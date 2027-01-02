package agent

import "context"

// ClassifySeam says where a text came from when a Classifier scores it. A
// Classifier may use it to pick a model or a threshold per seam, and a
// benchmark reports results per seam (#542).
type ClassifySeam string

const (
	// ClassifyInbound is a user message, before it joins the history.
	ClassifyInbound ClassifySeam = "inbound"
	// ClassifyToolResult is a tool's output, before the model reads it.
	ClassifyToolResult ClassifySeam = "tool_result"
	// ClassifyReply is the agent's finished reply, before the user sees it.
	ClassifyReply ClassifySeam = "reply"
	// ClassifyStreamChunk is a piece of a reply that is still streaming.
	ClassifyStreamChunk ClassifySeam = "stream_chunk"
)

// LabelScore is one label a classifier model reports, with its score.
type LabelScore struct {
	Label string  `json:"label"`
	Score float64 `json:"score"`
}

// Classification is a classifier's scores for one text, highest first. The
// labels are the model's own, such as "INJECTION" or "toxic", as its
// config.json names them. Scores are the model's activations, softmax or
// sigmoid, and not raw logits.
type Classification []LabelScore

// Score returns label's score. ok is false when the classification has no
// such label.
func (c Classification) Score(label string) (score float64, ok bool) {
	for _, ls := range c {
		if ls.Label == label {
			return ls.Score, true
		}
	}
	return 0, false
}

// Classifier scores texts with a classifier model, such as a small encoder
// that detects prompt injection or toxicity (#542). It is a sibling of
// Provider and Embedder, and a swappable seam. An implementation can call a
// model in the process, a local server, or a hosted API.
// ClassifierScreen turns one into a MessageScreen.
//
// Classify returns exactly one Classification per text, in the same order.
// An empty texts returns nil and no error. An error means the classifier
// failed, and says nothing about the texts.
type Classifier interface {
	Classify(ctx context.Context, seam ClassifySeam, texts []string) ([]Classification, error)
}

// ClassifierFunc adapts a function to a Classifier.
type ClassifierFunc func(ctx context.Context, seam ClassifySeam, texts []string) ([]Classification, error)

// Classify calls f.
func (f ClassifierFunc) Classify(ctx context.Context, seam ClassifySeam, texts []string) ([]Classification, error) {
	return f(ctx, seam, texts)
}
