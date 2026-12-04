package wordprob

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/provider"
)

// poolJSONL is the first 1,000 problems of GSM8K's train split, each with
// its worked solution. The eval's problems come from the test split, so
// none of them is in the pool.
//
//go:embed testdata/gsm8k-train.jsonl
var poolJSONL []byte

// solved is one problem in the pool, with its worked solution.
type solved struct {
	ID       int    `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Solution string `json:"solution"`
}

func pool() ([]solved, error) {
	var out []solved
	sc := bufio.NewScanner(bytes.NewReader(poolJSONL))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		var s solved
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, fmt.Errorf("wordprob: testdata/gsm8k-train.jsonl: %w", err)
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// examplesShown is how many solved problems the worked-examples step puts
// in front of each problem.
const examplesShown = 3

// exampleRules tells the model what the solved problems are for. Their
// solutions are terse, and without it 1.7B copies that and skips writing
// out the facts it is given (#391).
const exampleRules = "Solved problems like this one come before it. Use them to see how to set the problem up, then write out your own working in full: state each fact the problem gives, then work from them one step at a time."

// exampleSource labels each solved problem in the prompt.
const exampleSource = "A solved problem like this one"

// EmbedderEnv names the environment variable that picks the embedder the
// worked-examples step finds its examples with. Unset or "words" embeds
// with chakratest.StubEmbedder, a bag of words, with no model and no network.
// An http URL embeds through that OpenAI-compatible endpoint, such as a
// llama-server running Qwen3-Embedding with --embedding (see the README).
const EmbedderEnv = "WORDPROB_EMBEDDER"

// queryInstruct is the prefix Qwen3-Embedding wants on a query, and not on
// the documents it searches.
const queryInstruct = "Instruct: Given a math word problem, retrieve word problems that are solved the same way\nQuery: "

// examples finds the solved problems nearest a question.
type examples struct {
	emb   agent.Embedder
	query func(string) string
	pool  []solved
	vecs  []agent.Embedding
}

func embedderFromEnv() (agent.Embedder, func(string) string, error) {
	switch v := os.Getenv(EmbedderEnv); {
	case v == "" || v == "words":
		return chakratest.StubEmbedder{Dim: 512}, func(q string) string { return q }, nil
	case strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://"):
		e, err := provider.NewOpenAIEmbedder(provider.OpenAIEmbedderConfig{BaseURL: v, Model: "qwen3-embedding"})
		return e, func(q string) string { return queryInstruct + q }, err
	default:
		return nil, nil, fmt.Errorf("wordprob: %s=%q: want words or an http URL", EmbedderEnv, v)
	}
}

// embedBatch is how many texts one Embed call sends.
const embedBatch = 32

// newExamples embeds every pool question once, up front, so each problem
// costs one more embedding.
func newExamples(ctx context.Context, emb agent.Embedder, query func(string) string, ps []solved) (*examples, error) {
	x := &examples{emb: emb, query: query, pool: ps}
	for i := 0; i < len(ps); i += embedBatch {
		var texts []string
		for _, s := range ps[i:min(i+embedBatch, len(ps))] {
			texts = append(texts, s.Question)
		}
		vs, err := emb.Embed(ctx, texts)
		if err != nil {
			return nil, fmt.Errorf("wordprob: embedding the pool: %w", err)
		}
		if len(vs) != len(texts) {
			return nil, fmt.Errorf("wordprob: embedding the pool: got %d vectors for %d texts", len(vs), len(texts))
		}
		x.vecs = append(x.vecs, vs...)
	}
	return x, nil
}

// nearest returns the k pool problems nearest question, nearest first,
// with each one's cosine.
func (x *examples) nearest(ctx context.Context, question string, k int) ([]solved, []float64, error) {
	vs, err := x.emb.Embed(ctx, []string{x.query(question)})
	if err != nil {
		return nil, nil, err
	}
	if len(vs) != 1 {
		return nil, nil, fmt.Errorf("wordprob: got %d vectors for 1 text", len(vs))
	}
	idx := make([]int, len(x.pool))
	cos := make([]float64, len(x.pool))
	for i := range x.pool {
		idx[i], cos[i] = i, vs[0].Cosine(x.vecs[i])
	}
	slices.SortStableFunc(idx, func(a, b int) int { return cmp.Compare(cos[b], cos[a]) })
	var out []solved
	var scores []float64
	for _, i := range idx[:min(k, len(idx))] {
		out, scores = append(out, x.pool[i]), append(scores, cos[i])
	}
	return out, scores, nil
}

// retriever offers the nearest solved problems as snippets, each with its
// worked solution and answer line, so the model sees what a finished
// solution looks like.
func (x *examples) retriever() memory.Retriever {
	return memory.NewRetriever("worked examples", func(ctx context.Context, q memory.RetrievalQuery) ([]memory.Snippet, error) {
		near, scores, err := x.nearest(ctx, q.Task, examplesShown)
		if err != nil {
			return nil, err
		}
		var out []memory.Snippet
		for i, s := range near {
			out = append(out, memory.Snippet{
				Source: fmt.Sprintf("%s (GSM8K train #%d)", exampleSource, s.ID),
				Text:   "Problem: " + s.Question + "\nSolution:\n" + s.Solution + "\nAnswer: " + s.Answer,
				Score:  scores[i],
			})
		}
		return out, nil
	})
}

// withExamples puts the solved problems nearest each problem in front of
// it, as a user message, since some chat templates reject a system message
// that isn't first.
func (x *examples) withExamples(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
	cfg.Instructions += "\n" + exampleRules
	cfg.StepStages = append(slices.Clone(cfg.StepStages), memory.NewRetrievalStage(memory.RetrievalConfig{
		Retrievers: []memory.Retriever{x.retriever()},
		AsUser:     true,
	}))
	return cfg, nil
}

// ExamplesLadder compares chain of thought with and without worked
// examples on the GSM8K problems (#391), then votes over the drafts with
// examples. It is its own ladder so the main ladder's search steps don't
// send the examples into every step and judge prompt. Run it with
// make exercise LADDER=examples, and set WORDPROB_EMBEDDER to pick the
// embedder.
func ExamplesLadder(ctx context.Context) (eval.Ladder, func(), error) {
	ps, err := problems()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	sp, err := pool()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	emb, query, err := embedderFromEnv()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	x, err := newExamples(ctx, emb, query, sp)
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	return eval.Ladder{
		Name: "wordprob examples",
		Steps: []eval.Step{
			{Name: "chain of thought", Configure: withCoT},
			{Name: "+ worked examples", Configure: x.withExamples},
			{Name: "+ checked vote", Driver: checkedVote(draws, 0)},
		},
		Cases: casesOf(ps),
	}, func() {}, nil
}
