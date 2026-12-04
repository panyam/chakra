package agent

import (
	"context"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func TestGenerationLogprobsMerge(t *testing.T) {
	base := GenerationParams{Logprobs: &LogprobsRequest{TopK: 1}}
	if got := base.merge(GenerationParams{}); got.Logprobs == nil || got.Logprobs.TopK != 1 {
		t.Fatalf("an empty turn dropped the config's logprobs: %+v", got.Logprobs)
	}
	if got := base.merge(GenerationParams{Logprobs: &LogprobsRequest{TopK: 5}}); got.Logprobs.TopK != 5 {
		t.Fatalf("the turn's logprobs didn't win: %+v", got.Logprobs)
	}
}

// A turn's penalties merge field by field over the config's, and reach both
// the step and the structured finalize.
func TestGenerationPenaltiesMergeAndReachEveryCall(t *testing.T) {
	base := GenerationParams{Penalties: &SamplingPenalties{Repeat: floatPtr(1.1), Frequency: floatPtr(0.2)}}
	got := base.merge(GenerationParams{Penalties: &SamplingPenalties{Repeat: floatPtr(1.3), DRYMultiplier: floatPtr(0.8)}})
	if *got.Penalties.Repeat != 1.3 || *got.Penalties.Frequency != 0.2 || *got.Penalties.DRYMultiplier != 0.8 {
		t.Errorf("merge = %+v", *got.Penalties)
	}
	if *base.Penalties.Repeat != 1.1 || base.Penalties.DRYMultiplier != nil {
		t.Errorf("merge mutated the receiver: %+v", *base.Penalties)
	}
	if got := base.merge(GenerationParams{}); got.Penalties == nil || *got.Penalties.Repeat != 1.1 {
		t.Errorf("zero override: %+v", got.Penalties)
	}
	if got := (GenerationParams{}).merge(base); got.Penalties == nil || *got.Penalties.Frequency != 0.2 {
		t.Errorf("override onto an empty config: %+v", got.Penalties)
	}

	p := NewStubProvider(StubTurn{Text: "done"}, StubTurn{Text: `{"ok":true}`})
	r, err := NewRunner(RunnerConfig{
		Provider:       p,
		ResponseSchema: core.NewRawJSON([]byte(`{"type":"object"}`)),
		Generation:     base,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunTurn(context.Background(), TurnRequest{
		History:    []Message{{Role: RoleUser, Text: "hi"}},
		Generation: GenerationParams{Penalties: &SamplingPenalties{Presence: floatPtr(0.4)}},
	}); err != nil {
		t.Fatal(err)
	}
	reqs := p.Requests()
	if len(reqs) != 2 {
		t.Fatalf("want 2 requests (step + finalize), got %d", len(reqs))
	}
	for i, req := range reqs {
		if req.Penalties == nil || *req.Penalties.Repeat != 1.1 || *req.Penalties.Presence != 0.4 {
			t.Errorf("request %d Penalties = %+v", i, req.Penalties)
		}
	}
}

func TestGenerationSeedMerge(t *testing.T) {
	base := GenerationParams{Seed: intPtr(1)}
	if got := base.merge(GenerationParams{}); got.Seed == nil || *got.Seed != 1 {
		t.Errorf("zero override: Seed = %v, want inherited 1", got.Seed)
	}
	if got := base.merge(GenerationParams{Seed: intPtr(0)}); got.Seed == nil || *got.Seed != 0 {
		t.Errorf("explicit 0 override: Seed = %v, want 0", got.Seed)
	}
}
func intPtr(n int) *int { return &n }
