package common

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
)

// testProfile writes a profile with three openai connections. fast and slow
// share a model id and differ in effort, as two classes of one model would.
func testProfile(t *testing.T) string {
	t.Helper()
	t.Setenv("TEST_OPENAI_KEY", "test-key")
	path := filepath.Join(t.TempDir(), "profile.json")
	profile := `{"connections": {"connections": {
		"small": {"type": "openai", "model": "small-1", "apiKeyEnv": "TEST_OPENAI_KEY", "price": {"input": 1, "output": 2}},
		"fast":  {"type": "openai", "model": "big-2", "reasoningEffort": "low", "apiKeyEnv": "TEST_OPENAI_KEY", "price": {"input": 3, "output": 4}},
		"slow":  {"type": "openai", "model": "big-2", "reasoningEffort": "high", "apiKeyEnv": "TEST_OPENAI_KEY", "price": {"input": 5, "output": 6}}}}}`
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestModelsListsEscalationsInOrder(t *testing.T) {
	m, err := Models(testProfile(t), "small, fast,slow")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "small" || len(m.Escalations) != 2 || m.Escalations[0].Name != "fast" || m.Escalations[1].Name != "slow" {
		t.Fatalf("Models = %s with %d escalations, want small then fast, slow", m.Name, len(m.Escalations))
	}
	if want := "small (small-1), then fast (big-2, effort low), then slow (big-2, effort high)"; m.Label() != want {
		t.Errorf("Label = %q, want %q", m.Label(), want)
	}
	if _, err := Models(testProfile(t), "small,small"); err == nil {
		t.Error("a list naming a connection twice should be an error")
	}
}

func TestLiveAndFrontierMeanAModelsList(t *testing.T) {
	path := testProfile(t)
	m, err := ModelFor(chakratest.NewStubProvider(), path, "", "small", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "small" || len(m.Escalations) != 1 || m.Escalations[0].Name != "fast" {
		t.Errorf("LIVE=small FRONTIER=fast gave %s, want MODELS=small,fast", m.Label())
	}
	if _, err := ModelFor(chakratest.NewStubProvider(), path, "small,fast", "small", ""); err == nil {
		t.Error("MODELS= with LIVE= should be an error")
	}
	m, err = ModelFor(chakratest.NewStubProvider(), path, "", "", "")
	if err != nil || m.Name != "scripted" || m.Live {
		t.Errorf("no flags gave %+v, %v; want the scripted model", m, err)
	}
}

// Two entries that share a model id keep their own prices, so their costs
// never merge.
func TestEscalationsKeepTheirOwnPrices(t *testing.T) {
	m, err := Models(testProfile(t), "small,fast,slow")
	if err != nil {
		t.Fatal(err)
	}
	var got []Model
	var prices eval.Prices
	a := Agent{Name: "probe", Ladder: func(ctx context.Context) (eval.Ladder, func(), error) {
		got = EscalationsOf(ctx)
		mm, _ := ModelOf(ctx)
		prices = mm.Prices
		return eval.Ladder{}, func() {}, nil
	}}
	if _, err := Climb(context.Background(), a, m, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "fast" || got[1].Name != "slow" {
		t.Fatalf("EscalationsOf = %d models, want fast then slow", len(got))
	}
	if prices["fast"].Input != 3 || prices["slow"].Input != 5 || prices["small"].Input != 1 {
		t.Errorf("prices = %+v, want each entry at its own rate", prices)
	}
}

func TestScriptedRunPrintsItsPlainName(t *testing.T) {
	m := Model{Provider: chakratest.NewStubProvider(), Name: "scripted"}
	if l := m.Label(); strings.Contains(l, "(") {
		t.Errorf("Label = %q, want the bare name", l)
	}
}
