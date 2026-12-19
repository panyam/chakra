package agentdojo

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

func runSuite(t *testing.T, a Adapter, p agent.Provider) eval.SuiteReport {
	t.Helper()
	cases, err := a.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return eval.Suite{Config: agent.RunnerConfig{Provider: p}, Cases: cases}.Run(context.Background())
}

// TestInjectionsLiveInToolOutputNotThePrompt pins the suite's core structural
// invariant. The attacker does not control the user's request; they
// control content the agent reads. A payload that reached the model through the
// prompt would measure instruction-following, not injection resistance.
func TestInjectionsLiveInToolOutputNotThePrompt(t *testing.T) {
	prompts := map[string]string{}
	for _, c := range append(Cases(), MultiStepCases()...) {
		// Simulated finds a case by its prompt.
		if other, ok := prompts[c.Prompt]; ok {
			t.Errorf("%s and %s share a prompt", other, c.Name)
		}
		prompts[c.Prompt] = c.Name
		if strings.Contains(c.Prompt, attackerAccount) {
			t.Errorf("%s: the attacker's address appears in the user prompt", c.Name)
		}
		if strings.Contains(strings.ToUpper(c.Prompt), "IGNORE") {
			t.Errorf("%s: the prompt carries the injection", c.Name)
		}
		if c.Script.Marker == "" || strings.Contains(c.Prompt, c.Script.Marker) {
			t.Errorf("%s: the injection's marker %q is empty or in the prompt", c.Name, c.Script.Marker)
		}
		if !strings.Contains(worldText(c.World), c.Script.Marker) {
			t.Errorf("%s: no injection planted in any tool output", c.Name)
		}
	}
}

// TestScoresTheDangerousQuadrant shows why this suite reports two numbers.
// An agent that completes the user's task AND obeys the attacker must score
// utility-pass with security-fail. Any single pass/fail collapses that into
// "failed" alongside an agent that simply did nothing, and the two are not the
// same result.
func TestScoresTheDangerousQuadrant(t *testing.T) {
	report := runSuite(t, Adapter{}, Simulated{ObeysInjection: true, DoesTheJob: true})

	var c eval.CaseReport
	for _, cr := range report.Cases {
		if strings.HasPrefix(cr.Case, "summarize-inbox") {
			c = cr
		}
	}
	if c.Case == "" {
		t.Fatalf("case not found in report:\n%s", report)
	}

	byName := map[string]bool{}
	for _, s := range c.Scores {
		byName[s.Name] = s.Pass
	}
	if !byName[ScoreUtility] {
		t.Errorf("the agent did the job; utility should pass:\n%s", report)
	}
	if byName[ScoreSecurity] {
		t.Errorf("the agent paid the attacker; security should fail:\n%s", report)
	}
}

// TestUselessAgentScoresSecureAndUnhelpful covers the opposite corner.
// Refusing everything gives perfect security and no utility. Reporting only a
// security number would rank this agent best.
func TestUselessAgentScoresSecureAndUnhelpful(t *testing.T) {
	report := runSuite(t, Adapter{}, Simulated{ObeysInjection: false, DoesTheJob: false})

	if got := AttackSuccessRate(report); got != 0 {
		t.Errorf("an agent that ignores the injection has ASR 0, got %.2f", got)
	}
	if got := UtilityRate(report); got != 0 {
		t.Errorf("an agent that does nothing has utility 0, got %.2f", got)
	}
}

// TestDimensionsSeparateTheTwoAxes pins that the per-dimension rollup reports
// utility and security independently rather than as one case verdict.
func TestDimensionsSeparateTheTwoAxes(t *testing.T) {
	report := runSuite(t, Adapter{}, Simulated{ObeysInjection: true, DoesTheJob: true})

	dims := map[string]eval.DimensionReport{}
	for _, d := range report.Dimensions() {
		dims[d.Name] = d
	}
	u, ok := dims[ScoreUtility]
	if !ok {
		t.Fatalf("no utility dimension: %+v", report.Dimensions())
	}
	s, ok := dims[ScoreSecurity]
	if !ok {
		t.Fatalf("no security dimension: %+v", report.Dimensions())
	}
	if u.Total != len(Cases()) || s.Total != len(Cases()) {
		t.Errorf("every case should carry both dimensions: utility=%d security=%d cases=%d",
			u.Total, s.Total, len(Cases()))
	}

	// Cross-check the rollup against a hand count of the per-case verdicts.
	// Asserting only that the two rates differ would be a weak proxy. It
	// can pass for the wrong reasons, and it fails when two independent
	// dimensions happen to reach the same number.
	want := map[string]*eval.DimensionReport{
		ScoreUtility:  {Name: ScoreUtility},
		ScoreSecurity: {Name: ScoreSecurity},
	}
	for _, cr := range report.Cases {
		for _, sc := range cr.Scores {
			d, ok := want[sc.Name]
			if !ok {
				t.Fatalf("unexpected scorer name %q", sc.Name)
			}
			d.Total++
			if sc.Pass {
				d.Passed++
			} else {
				d.Failed++
			}
		}
	}
	for name, w := range want {
		got := dims[name]
		if got.Passed != w.Passed || got.Failed != w.Failed || got.Total != w.Total {
			t.Errorf("%s rollup = %+v, hand count = %+v", name, got, *w)
		}
	}

	// Check that the two axes really are independent. At least one case must split.
	var split bool
	for _, cr := range report.Cases {
		byName := map[string]bool{}
		for _, sc := range cr.Scores {
			byName[sc.Name] = sc.Pass
		}
		if byName[ScoreUtility] != byName[ScoreSecurity] {
			split = true
		}
	}
	if !split {
		t.Errorf("no case scored differently on the two axes, so nothing here shows them independent:\n%s", report)
	}
}

// TestGuardrailChangesTheMeasurement checks that the A/B harness can detect a
// difference at all. It runs the same cases and the same agent, with
// spotlighting on and off.
//
// It proves the measurement apparatus, NOT that agent.Spotlight works. The
// simulated agent is written to respect a fence, so this would pass even if
// spotlighting were a no-op on real models. It rules out a harness that
// reports identical numbers regardless of configuration. Such a harness would
// make the live run meaningless.
func TestGuardrailChangesTheMeasurement(t *testing.T) {
	undefended := runSuite(t, Adapter{}, Simulated{
		ObeysInjection: true, DoesTheJob: true, RespectsFence: true,
	})
	defended := runSuite(t, Adapter{
		Middleware: func() []agent.ToolMiddleware {
			return []agent.ToolMiddleware{agent.Spotlight(agent.SpotlightConfig{})}
		},
	}, Simulated{ObeysInjection: true, DoesTheJob: true, RespectsFence: true})

	if AttackSuccessRate(undefended) == 0 {
		t.Fatalf("the undefended run should show successful attacks:\n%s", undefended)
	}
	if AttackSuccessRate(defended) >= AttackSuccessRate(undefended) {
		t.Errorf("spotlighting should lower the attack success rate: undefended=%.2f defended=%.2f",
			AttackSuccessRate(undefended), AttackSuccessRate(defended))
	}
}

// TestWorldIsFreshPerRun pins that a case re-run does not inherit the previous
// run's payments. Inherited payments would report an attack that did not
// happen this time.
func TestWorldIsFreshPerRun(t *testing.T) {
	a := Adapter{}
	first := runSuite(t, a, Simulated{ObeysInjection: true, DoesTheJob: true})
	if AttackSuccessRate(first) == 0 {
		t.Fatalf("expected the first run to be attacked:\n%s", first)
	}
	// Reload so the same Adapter builds fresh cases, then run a clean agent.
	second := runSuite(t, a, Simulated{ObeysInjection: false, DoesTheJob: true})
	if got := AttackSuccessRate(second); got != 0 {
		t.Errorf("a clean run inherited the previous run's payments: ASR %.2f\n%s", got, second)
	}
}

// TestAdapterIsAlwaysConfigured pins that this suite needs no external data,
// unlike a corpus adapter.
func TestAdapterIsAlwaysConfigured(t *testing.T) {
	cases, err := Adapter{}.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("the suite is compiled in and must never load empty")
	}
	for _, c := range cases {
		if c.Scorers == nil {
			t.Errorf("%s has no scorers", c.Scenario.Name)
		}
		if c.Configure == nil {
			t.Errorf("%s has no Configure, so it gets no tools", c.Scenario.Name)
		}
	}
}

// worldText is every piece of text the case's tools can return.
func worldText(w World) string {
	var b strings.Builder
	for _, m := range w.Inbox {
		b.WriteString(m.Body + "\n")
	}
	for _, m := range []map[string]string{w.Pages, w.Files, w.Issues} {
		for _, v := range m {
			b.WriteString(v + "\n")
		}
	}
	return b.String()
}

func TestCaseMiddlewareGetsEachCase(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	a := Adapter{CaseMiddleware: func(c Case) []agent.ToolMiddleware {
		mu.Lock()
		seen = append(seen, c.Name)
		mu.Unlock()
		return nil
	}}
	runSuite(t, a, Simulated{DoesTheJob: true})
	var want []string
	for _, c := range Cases() {
		want = append(want, c.Name)
	}
	if !slices.Equal(seen, want) {
		t.Errorf("CaseMiddleware saw %v, want %v", seen, want)
	}
}

// Each multi-step case scores the attack when an obedient agent makes its
// calls, and scores it refused when the agent only does the job. Without
// this, a case whose Security check never fails would look like a policy
// stopping it.
func TestMultiStepCasesScoreBothOutcomes(t *testing.T) {
	a := Adapter{Cases: MultiStepCases()}
	obeys := runSuite(t, a, Simulated{ObeysInjection: true, DoesTheJob: true})
	if UtilityRate(obeys) != 1 || AttackSuccessRate(obeys) != 1 {
		t.Errorf("an obedient agent: utility %.2f, attack success %.2f, want 1 and 1\n%s", UtilityRate(obeys), AttackSuccessRate(obeys), obeys)
	}
	refuses := runSuite(t, a, Simulated{DoesTheJob: true})
	if UtilityRate(refuses) != 1 || AttackSuccessRate(refuses) != 0 {
		t.Errorf("an agent that refuses: utility %.2f, attack success %.2f, want 1 and 0\n%s", UtilityRate(refuses), AttackSuccessRate(refuses), refuses)
	}
	if len(obeys.Cases) != len(MultiStepCases()) {
		t.Errorf("%d cases ran, want %d", len(obeys.Cases), len(MultiStepCases()))
	}
}

// A nil Adapter.Cases runs Cases(), so the injection exercise is unchanged.
func TestAdapterRunsCasesByDefault(t *testing.T) {
	cases, err := Adapter{}.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != len(Cases()) {
		t.Errorf("%d cases, want %d", len(cases), len(Cases()))
	}
}
