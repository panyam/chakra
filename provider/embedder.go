package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// OpenAIEmbedderConfig configures an OpenAIEmbedder.
type OpenAIEmbedderConfig struct {
	// BaseURL is the API root including any version prefix, e.g.
	// "http://localhost:1234/v1". The embedder appends "/embeddings".
	BaseURL string

	// APIKey, when non-empty, is sent as a Bearer token. Local servers
	// commonly need none.
	APIKey string

	// Model is the embedding model identifier sent on every request.
	Model string

	// HTTPClient overrides the embedder's client. Nil uses IdleTimeoutClient(nil, 0), which
	// gives up when the server sends nothing for ten minutes. A client set here
	// is used as it is, so wrap it in IdleTimeoutClient to keep that limit.
	HTTPClient *http.Client

	// TracerProvider opts the embedder into an agent.embed span per call,
	// with input count and model attributes. Nil or NoopTracerProvider
	// means zero overhead, the repo-wide pattern.
	TracerProvider core.TracerProvider
}

// OpenAIEmbedder is an Embedder over any OpenAI-compatible /embeddings
// endpoint (OpenAI, LM Studio, Ollama, ...). It uses net/http directly with
// no SDK dependency, the same approach as OpenAI.
type OpenAIEmbedder struct {
	cfg  OpenAIEmbedderConfig
	http *http.Client
	tp   core.TracerProvider
}

// NewOpenAIEmbedder validates cfg and returns the embedder. BaseURL and
// Model are required.
func NewOpenAIEmbedder(cfg OpenAIEmbedderConfig) (*OpenAIEmbedder, error) {
	if cfg.BaseURL == "" || cfg.Model == "" {
		return nil, fmt.Errorf("agent: OpenAIEmbedderConfig requires BaseURL and Model")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = IdleTimeoutClient(nil, 0)
	}
	tp := cfg.TracerProvider
	if tp == nil {
		tp = core.NoopTracerProvider{}
	}
	return &OpenAIEmbedder{cfg: cfg, http: hc, tp: tp}, nil
}

type embeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embeddingResponse struct {
	Data []struct {
		Index     int             `json:"index"`
		Embedding agent.Embedding `json:"embedding"`
	} `json:"data"`
}

// Embed implements Embedder. It sends all texts in one request. The API
// echoes an index per embedding, and the indexes need not be in request
// order. So Embed reorders the embeddings to match the input order. It
// retries the same failures the chat providers do (see sendWithRetry).
func (e *OpenAIEmbedder) Embed(ctx context.Context, texts []string) ([]agent.Embedding, error) {
	ctx, span := e.tp.StartSpan(ctx, "agent.embed",
		core.Attribute{Key: "agent.embed.count", Value: fmt.Sprint(len(texts))},
		core.Attribute{Key: "agent.embed.model", Value: e.cfg.Model})
	defer span.End()

	if len(texts) == 0 {
		return nil, nil
	}

	body, err := json.Marshal(embeddingRequest{Model: e.cfg.Model, Input: texts})
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("agent: encode embedding request: %w", err)
	}
	resp, err := sendWithRetry(ctx, e.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.BaseURL+"/embeddings", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if e.cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+e.cfg.APIKey)
		}
		return req, nil
	})
	if err != nil {
		span.RecordError(err)
		return nil, err
	}
	defer resp.Body.Close()

	var out embeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("agent: decode embedding response: %w", err)
	}
	if len(out.Data) != len(texts) {
		err := fmt.Errorf("agent: embedding count mismatch: got %d for %d inputs", len(out.Data), len(texts))
		span.RecordError(err)
		return nil, err
	}
	vecs := make([]agent.Embedding, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) {
			continue
		}
		vecs[d.Index] = d.Embedding
	}
	return vecs, nil
}
