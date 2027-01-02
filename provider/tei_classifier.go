package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// DefaultTEIMaxBatch is the most texts TEIClassifier sends in one request.
// It matches TEI's default --max-client-batch-size, and TEI refuses a
// larger request.
const DefaultTEIMaxBatch = 32

// TEIClassifierConfig configures a TEIClassifier.
type TEIClassifierConfig struct {
	// BaseURL is the TEI server's root, such as "http://localhost:8080". The
	// classifier appends "/predict". A server behind iplane's router takes
	// its deployment path, as in "http://host:8080/v1/<deploy-id>".
	BaseURL string

	// APIKey, when non-empty, is sent as a Bearer token. It matches TEI's
	// --api-key. A local server commonly needs none.
	APIKey string

	// MaxBatch caps the texts in one request. Zero uses DefaultTEIMaxBatch.
	// Set it to the server's --max-client-batch-size when that differs.
	MaxBatch int

	// HTTPClient overrides the classifier's client. Nil uses
	// IdleTimeoutClient(nil, 0).
	HTTPClient *http.Client

	// TracerProvider opts the classifier into an agent.classify span per
	// call. Nil means no spans.
	TracerProvider core.TracerProvider
}

// TEIClassifier is a Classifier over Hugging Face Text Embeddings
// Inference's /predict endpoint (#542). TEI serves sequence classifiers,
// DeBERTa and ModernBERT among them, from one Rust process on CPU or GPU, and
// labels each score from the model's config.json. It uses net/http with no
// SDK, as OpenAIEmbedder does.
//
// TEI serves one model per server, so the config names no model.
type TEIClassifier struct {
	cfg  TEIClassifierConfig
	http *http.Client
	tp   core.TracerProvider
}

// NewTEIClassifier validates cfg and returns the classifier. BaseURL is
// required.
func NewTEIClassifier(cfg TEIClassifierConfig) (*TEIClassifier, error) {
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("agent: TEIClassifierConfig requires BaseURL")
	}
	if cfg.MaxBatch < 0 {
		return nil, fmt.Errorf("agent: TEIClassifierConfig.MaxBatch is negative")
	}
	if cfg.MaxBatch == 0 {
		cfg.MaxBatch = DefaultTEIMaxBatch
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = core.NoopTracerProvider{}
	}
	return &TEIClassifier{cfg: cfg, http: hc, tp: tp}, nil
}

// teiPredictRequest is TEI's batch form. Each text goes in a list of its
// own: a flat ["a", "b"] is one sentence pair to TEI, not two texts.
type teiPredictRequest struct {
	Inputs [][]string `json:"inputs"`
}

// Classify implements Classifier. It sends the texts in batches of at most
// MaxBatch, one request at a time, and sorts each result highest first. TEI
// sorts its own, and Classify sorts again so the order doesn't rest on that.
// It retries the same failures the chat providers do (see sendWithRetry).
// The seam isn't sent: one TEI server runs one model for every seam.
func (c *TEIClassifier) Classify(ctx context.Context, seam agent.ClassifySeam, texts []string) ([]agent.Classification, error) {
	ctx, span := c.tp.StartSpan(ctx, "agent.classify",
		core.Attribute{Key: "agent.classify.count", Value: fmt.Sprint(len(texts))},
		core.Attribute{Key: "agent.classify.seam", Value: string(seam)})
	defer span.End()

	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]agent.Classification, 0, len(texts))
	for start := 0; start < len(texts); start += c.cfg.MaxBatch {
		end := min(start+c.cfg.MaxBatch, len(texts))
		batch, err := c.predict(ctx, texts[start:end])
		if err != nil {
			span.RecordError(err)
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c *TEIClassifier) predict(ctx context.Context, texts []string) ([]agent.Classification, error) {
	inputs := make([][]string, len(texts))
	for i, t := range texts {
		inputs[i] = []string{t}
	}
	body, err := json.Marshal(teiPredictRequest{Inputs: inputs})
	if err != nil {
		return nil, fmt.Errorf("agent: encode TEI predict request: %w", err)
	}
	resp, err := sendWithRetry(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/predict", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if c.cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var out []agent.Classification
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("agent: decode TEI predict response: %w", err)
	}
	if len(out) != len(texts) {
		return nil, fmt.Errorf("agent: TEI returned %d classifications for %d texts", len(out), len(texts))
	}
	for _, cl := range out {
		sort.SliceStable(cl, func(i, j int) bool { return cl[i].Score > cl[j].Score })
	}
	return out, nil
}
