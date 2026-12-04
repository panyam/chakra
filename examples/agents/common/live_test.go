package common

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
)

// An anthropic connection runs on Anthropic's SDK, as it does in agentchat,
// so a ladder can ask it for an effort (#403).
func TestLiveBuildsAnthropicOnTheSDK(t *testing.T) {
	t.Setenv("TEST_ANTHROPIC_KEY", "test-key")
	path := filepath.Join(t.TempDir(), "profile.json")
	profile := `{"connections": {"connections": {"haiku": {"type": "anthropic", "model": "claude-haiku-5-5", "apiKeyEnv": "TEST_ANTHROPIC_KEY", "maxTokens": 1000}}}}`
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Live(path, "haiku")
	if err != nil {
		t.Fatal(err)
	}
	if efforts := agent.CapabilitiesOf(m.Provider).Effort; !slices.Contains(efforts, agent.EffortHigh) || !slices.Contains(efforts, "max") {
		t.Errorf("efforts = %v, want the SDK provider's, with high and max", efforts)
	}
}

// Climb puts the model it runs on in the ladder's ctx, so a ladder can shape
// its steps to what the model's provider sends.
func TestClimbGivesTheLadderItsModel(t *testing.T) {
	stub := chakratest.NewStubProvider()
	var got Model
	var ok bool
	a := Agent{Name: "probe", Ladder: func(ctx context.Context) (l eval.Ladder, stop func(), err error) {
		got, ok = ModelOf(ctx)
		return eval.Ladder{}, func() {}, nil
	}}
	if _, err := Climb(context.Background(), a, Model{Provider: stub, Name: "stub"}, nil); err != nil {
		t.Fatal(err)
	}
	if !ok || got.Name != "stub" || got.Provider != agent.Provider(stub) {
		t.Errorf("ModelOf = %+v, %v; want the stub model", got, ok)
	}
}
