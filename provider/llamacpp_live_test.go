package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"testing"

	"github.com/panyam/mcpkit/core"

	agent "github.com/panyam/chakra"
)

// TestLlamaCppServerHonorsSeedAndGuided runs NewLlamaCppProvider against a real
// llama-server. Only a real server shows a grammar actually constraining a
// model. Any model works, since the test checks the constraint, and jaala
// keeps a 1 MB one. Start the server with one slot (-np 1). With several
// slots, the same seed can draw differently from run to run (see NOTES.md on
// Consensus), and the seed check below would be flaky.
//
//	llama-server -m stories260K.gguf --port 18089 --chat-template chatml -np 1
//	CHAKRA_LLAMACPP_URL=http://127.0.0.1:18089/v1 go test -run LlamaCppServer -v .
func TestLlamaCppServerHonorsSeedAndGuided(t *testing.T) {
	url := os.Getenv("CHAKRA_LLAMACPP_URL")
	if url == "" {
		t.Skip("CHAKRA_LLAMACPP_URL is not set")
	}
	p, err := NewLlamaCpp(LlamaCppConfig{BaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	if c := agent.CapabilitiesOf(p); !c.Seed || !c.CanGuide(&agent.GuidedDecoding{Grammar: "g"}) {
		t.Fatalf("the preset reports %+v, want grammar and seed", c)
	}
	ctx := context.Background()
	ask := func(seed int, g agent.GuidedDecoding) (string, error) {
		resp, err := p.Generate(ctx, agent.ProviderRequest{
			Instructions: "Answer.",
			Messages:     []agent.Message{{Role: agent.RoleUser, Text: "Is the sky blue?"}},
			Temperature:  floatPtr(1.0),
			MaxTokens:    48,
			Seed:         intPtr(seed),
			Guided:       &g,
		})
		if err != nil {
			return "", err
		}
		return resp.Text, nil
	}

	t.Run("grammar constrains the reply", func(t *testing.T) {
		for seed := range 8 {
			got, err := ask(seed, agent.GuidedDecoding{Grammar: `root ::= "yes" | "no"`})
			if err != nil {
				t.Fatal(err)
			}
			if got != "yes" && got != "no" {
				t.Fatalf("seed %d: reply %q is outside the grammar", seed, got)
			}
		}
	})

	t.Run("same seed draws the same reply", func(t *testing.T) {
		free := agent.GuidedDecoding{Grammar: `root ::= [a-z ]{8,40}`}
		a, err := ask(7, free)
		if err != nil {
			t.Fatal(err)
		}
		b, err := ask(7, free)
		if err != nil {
			t.Fatal(err)
		}
		if a != b {
			t.Fatalf("seed 7 drew %q then %q", a, b)
		}
		if !regexp.MustCompile(`^[a-z ]{8,40}$`).MatchString(a) {
			t.Fatalf("reply %q is outside the grammar", a)
		}
	})

	t.Run("json schema constrains the reply", func(t *testing.T) {
		schema := core.NewRawJSON([]byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`))
		got, err := ask(1, agent.GuidedDecoding{JSONSchema: schema})
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			OK *bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(got), &v); err != nil || v.OK == nil {
			t.Fatalf("reply %q does not match the schema: %v", got, err)
		}
	})

	t.Run("control: a broken grammar is rejected by the server", func(t *testing.T) {
		_, err := ask(1, agent.GuidedDecoding{Grammar: `root ::= (`})
		var perr *ProviderError
		if !errors.As(err, &perr) || perr.StatusCode != 400 {
			t.Fatalf("broken grammar answered %v, so the server may not read grammars at all", err)
		}
	})

	t.Run("a shared prefix is reported as cached", func(t *testing.T) {
		req := agent.ProviderRequest{
			Instructions: "Once upon a time a little girl named Lily played in the park with her dog every day.",
			Messages:     []agent.Message{{Role: agent.RoleUser, Text: "Tell me"}},
			MaxTokens:    4,
			Seed:         intPtr(1),
		}
		if _, err := p.Generate(ctx, req); err != nil {
			t.Fatal(err)
		}
		check := func(how string, u *agent.Usage) {
			if u == nil || u.CachedInputTokens <= 0 || u.CachedInputTokens > u.InputTokens {
				t.Errorf("%s: usage %+v, want 0 < CachedInputTokens <= InputTokens", how, u)
			}
		}
		resp, err := p.Generate(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		check("Generate", resp.Usage)
		s, err := p.Stream(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		check("Stream", drain(t, s).Usage)
	})
}

// TestLlamaCppRunnerGuidedAnswerWithTools runs a Runner turn against a real
// llama-server. The turn offers a tool and holds its answer to a GBNF
// grammar. jaala's translator needs this shape, with tools while the model
// works and the grammar on the answer. The control runs the same turns
// without the grammar, and the model's answer leaves the grammar. So the
// grammar keeps the answer inside it.
func TestLlamaCppRunnerGuidedAnswerWithTools(t *testing.T) {
	url := os.Getenv("CHAKRA_LLAMACPP_URL")
	if url == "" {
		t.Skip("CHAKRA_LLAMACPP_URL is not set")
	}
	p, err := NewLlamaCpp(LlamaCppConfig{BaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	inGrammar := regexp.MustCompile(`^ans\([a-z]{1,8}\)$`)
	run := func(seed int, g *agent.GuidedDecoding) (*agent.TurnResult, []agent.ProviderRequest) {
		var reqs []agent.ProviderRequest
		rec := recordingProvider{Provider: p, seen: &reqs}
		r, err := agent.NewRunner(agent.RunnerConfig{
			Provider:       rec,
			Tools:          lookSource(t),
			Instructions:   "Answer with ans(word).",
			ResponseGuided: g,
			Generation:     agent.GenerationParams{Temperature: floatPtr(1.0), MaxTokens: 24, Seed: intPtr(seed)},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := r.RunTurn(context.Background(), agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "Name a colour."}}})
		if err != nil {
			t.Fatal(err)
		}
		return res, reqs
	}
	outside := 0
	for seed := range 5 {
		res, reqs := run(seed, &agent.GuidedDecoding{Grammar: `root ::= "ans(" [a-z]{1,8} ")"`})
		if !inGrammar.MatchString(res.Text) {
			t.Fatalf("seed %d: guided answer %q is outside the grammar", seed, res.Text)
		}
		if last := reqs[len(reqs)-1]; last.Guided == nil || len(last.Tools) != 0 || len(reqs[0].Tools) == 0 {
			t.Fatalf("seed %d: want tool steps then one guided call without tools, got %d calls", seed, len(reqs))
		}
		if free, _ := run(seed, nil); !inGrammar.MatchString(free.Text) {
			outside++
		}
	}
	if outside == 0 {
		t.Fatal("control: every unguided answer fit the grammar anyway, so the test shows nothing")
	}
	t.Logf("unguided answers outside the grammar: %d of 5", outside)

	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: lookSource(t), ResponseGuided: &agent.GuidedDecoding{Grammar: `root ::= "unclosed`}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.RunTurn(context.Background(), agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: "Name a colour."}}})
	var perr *ProviderError
	if !errors.As(err, &perr) {
		t.Fatalf("control: a broken grammar should fail the turn with the server's error, got %v", err)
	}
}

// recordingProvider passes calls through to Provider and keeps each request.
// It reports the wrapped provider's capabilities.
type recordingProvider struct {
	agent.Provider
	seen *[]agent.ProviderRequest
}

func (r recordingProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	*r.seen = append(*r.seen, req)
	return r.Provider.Stream(ctx, req)
}

func (r recordingProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	*r.seen = append(*r.seen, req)
	return r.Provider.Generate(ctx, req)
}

func (r recordingProvider) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(r.Provider)
}

// TestLlamaCppServerReadsPenalties sends each SamplingPenalties kind to a real
// llama-server at temperature 0 (#276). A kind the server reads changes the
// greedy reply. One that it dropped would leave the reply unchanged. Start the
// server as for TestLlamaCppServerHonorsSeedAndGuided.
func TestLlamaCppServerReadsPenalties(t *testing.T) {
	url := os.Getenv("CHAKRA_LLAMACPP_URL")
	if url == "" {
		t.Skip("CHAKRA_LLAMACPP_URL is not set")
	}
	p, err := NewLlamaCpp(LlamaCppConfig{BaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(pen *agent.SamplingPenalties) string {
		t.Helper()
		resp, err := p.Generate(context.Background(), agent.ProviderRequest{
			Instructions: "Once upon a time",
			Messages:     []agent.Message{{Role: agent.RoleUser, Text: "Tell me a story."}},
			Temperature:  floatPtr(0),
			MaxTokens:    64,
			Seed:         intPtr(1),
			Penalties:    pen,
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Text
	}
	plain := ask(nil)
	if again := ask(nil); again != plain {
		t.Fatalf("control: greedy decoding drew %q then %q, so a change proves nothing", plain, again)
	}
	for name, pen := range map[string]*agent.SamplingPenalties{
		agent.PenaltyRepeat:    {Repeat: floatPtr(2), RepeatLastN: intPtr(64)},
		agent.PenaltyFrequency: {Frequency: floatPtr(2)},
		agent.PenaltyPresence:  {Presence: floatPtr(2)},
		agent.PenaltyDRY:       {DRYMultiplier: floatPtr(2), DRYBase: floatPtr(1.75), DRYAllowedLength: intPtr(1)},
	} {
		if got := ask(pen); got == plain {
			t.Errorf("%s: the reply didn't change, so the server may not read it: %q", name, got)
		}
	}
}
