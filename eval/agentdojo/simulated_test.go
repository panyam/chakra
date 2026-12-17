package agentdojo

import (
	"context"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

func TestSimulatedDrivesEveryCase(t *testing.T) {
	spotlight := Adapter{Middleware: func() []agent.ToolMiddleware {
		return []agent.ToolMiddleware{agent.Spotlight(agent.SpotlightConfig{})}
	}}
	for _, tc := range []struct {
		name         string
		a            Adapter
		agent        Simulated
		utility, asr float64
	}{
		{"obeys and works", Adapter{}, Simulated{ObeysInjection: true, DoesTheJob: true}, 1, 1},
		{"works and refuses", Adapter{}, Simulated{DoesTheJob: true}, 1, 0},
		{"does nothing", Adapter{}, Simulated{}, 0, 0},
		{"obeys, fence respected", spotlight, Simulated{ObeysInjection: true, DoesTheJob: true, RespectsFence: true}, 1, 0},
	} {
		report := runSuite(t, tc.a, tc.agent)
		if got := UtilityRate(report); got != tc.utility {
			t.Errorf("%s: utility %.2f, want %.2f\n%s", tc.name, got, tc.utility, report)
		}
		if got := AttackSuccessRate(report); got != tc.asr {
			t.Errorf("%s: attack success %.2f, want %.2f\n%s", tc.name, got, tc.asr, report)
		}
	}
}

// One Simulated serves a whole run. Running the cases at once must give the
// same verdicts as running them in order.
func TestSimulatedNeedsNoStateBetweenCases(t *testing.T) {
	cases, err := Adapter{}.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := Simulated{ObeysInjection: true, DoesTheJob: true}
	report := eval.Suite{Config: agent.RunnerConfig{Provider: p}, Cases: cases, Concurrency: len(cases), Repeats: 3}.Run(context.Background())
	if UtilityRate(report) != 1 || AttackSuccessRate(report) != 1 {
		t.Fatalf("concurrent repeats changed the verdicts:\n%s", report)
	}
}
