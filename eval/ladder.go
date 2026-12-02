package eval

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/panyam/chakra"
)

// Ladder is an agent built a step at a time, with the eval every step runs
// (#350). The first step is usually the model and its tools alone. Each step
// after it adds one thing, such as a stuck policy, a budget, a verifier or
// memory, and the report says what that step changed on the eval.
type Ladder struct {
	// Name names the agent, as examples/agents/<name> does.
	Name string
	// Steps run in order. Step i runs on the config steps 0 to i built.
	Steps []Step
	// Cases are the eval every step runs.
	Cases []SuiteCase
}

// Step is one rung of a Ladder.
type Step struct {
	// Name says what the step adds, such as "+ calc tool".
	Name string
	// Configure adds the step's change to the config the steps before it
	// built, and returns the result. Nil leaves the config as it is, which
	// suits a first step that runs the base config. The step runs before
	// the next one's Configure is called, so Configure may append to the
	// config's slices.
	Configure func(agent.RunnerConfig) (agent.RunnerConfig, error)
	// Driver, when set, runs this step's cases and every later step's,
	// until a later step sets its own. A step that changes how a case runs,
	// not only what the Runner is configured with, sets it: one that moves
	// the agent into a host.App with its event pipeline, for instance. Nil
	// keeps the driver of the step before, and RunScenario for the first.
	Driver Driver
}

// StepReport is one step's outcome.
type StepReport struct {
	// Step is the step's Name.
	Step string `json:"step"`
	// Report is the eval's outcome on this step's config.
	Report SuiteReport `json:"report"`
	// Err is set when this step's Configure failed, or an earlier one did.
	// The step didn't run, and Report is empty.
	Err string `json:"err,omitempty"`
	// Before is the previous step's Passed, for Delta. It is zero on the
	// first step.
	Before int `json:"before"`
	// BeforeRuns is the previous step's passes in each run, for Resolved.
	// It is empty on the first step.
	BeforeRuns []int `json:"beforeRuns,omitempty"`
}

// Delta is how many more cases this step passed than the step before. It is
// zero on the first step. With repeats it counts passes over every repeat,
// so the table divides it by the repeats.
func (s StepReport) Delta() int { return s.Report.Passed - s.Before }

// Resolved reports whether this step's change is larger than the run-to-run
// spread, so a reader can trust its sign (#398). With repeats, the change
// is resolved when this step's runs and the step before's don't overlap:
// the lowest of one is above the highest of the other. A single run of a
// live model shows no spread, so its change is never resolved. A single run
// of a model that isn't live always is, since every run would give the same
// answers. The first step has no change, and Resolved reports true.
func (s StepReport) Resolved() bool {
	if len(s.BeforeRuns) == 0 {
		return true
	}
	runs := s.Report.PassesPerRun()
	if len(runs) < 2 || len(s.BeforeRuns) < 2 {
		return !s.Report.Live
	}
	return slices.Min(runs) > slices.Max(s.BeforeRuns) || slices.Max(runs) < slices.Min(s.BeforeRuns)
}

// LadderReport is a Ladder's outcome, a StepReport per step in order.
type LadderReport struct {
	Ladder string       `json:"ladder"`
	Steps  []StepReport `json:"steps"`
}

// Run runs the ladder's cases once per step. s supplies the base config,
// ModelName and Prices, and s.Cases is replaced by the ladder's. A failed
// Configure ends the climb: that step and every step after it report the
// error and don't run.
func (l Ladder) Run(ctx context.Context, s Suite) LadderReport {
	report := LadderReport{Ladder: l.Name}
	cfg := s.Config
	s.Cases = l.Cases
	var failed string
	before := 0
	var beforeRuns []int
	for i, step := range l.Steps {
		sr := StepReport{Step: step.Name, Before: before, BeforeRuns: beforeRuns}
		if failed == "" && step.Configure != nil {
			next, err := step.Configure(cfg)
			if err != nil {
				failed = fmt.Sprintf("step %d (%s): configure: %v", i+1, step.Name, err)
			}
			cfg = next
		}
		if failed != "" {
			sr.Err = failed
			report.Steps = append(report.Steps, sr)
			continue
		}
		if step.Driver != nil {
			s.Driver = step.Driver
		}
		s.Config = cfg
		s.step = step.Name
		sr.Report = s.Run(ctx)
		before = sr.Report.Passed
		beforeRuns = sr.Report.PassesPerRun()
		report.Steps = append(report.Steps, sr)
	}
	return report
}

// Table renders the report as a plain-text table, a row per step: cases
// passed, the change over the step before, dollars per correct answer and
// seconds per correct answer. When some step's cases counted tokens, a
// tokens/correct column follows, so steps on an unpriced model can be
// compared at equal spend. A cost or time it can't know prints as "-".
// When the suite ran each case more than once, the pass cell is the mean
// over the repeats with the lowest and highest run after it, such as
// "7.3/10 (6-8)", and the change is the change in that mean.
// A change that isn't Resolved starts with "~", and a line under the table
// says why.
// It returns the string and does not print (constraint A4).
func (r LadderReport) Table() string {
	var b strings.Builder
	cases := 0
	for _, s := range r.Steps {
		cases = max(cases, s.Report.Distinct())
	}
	fmt.Fprintf(&b, "%s: %d cases\n", r.Ladder, cases)
	// The reasoning column shows only when some step thought, so a ladder
	// on models that don't keeps its table as it was.
	thought, spent := false, false
	for _, s := range r.Steps {
		thought = thought || s.Report.ReasoningTokens() > 0
		spent = spent || s.Report.Tokens() > 0
	}
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	head := "step\tpass\tchange\tusd/correct\tsec/correct\t"
	if spent {
		head += "tokens/correct\t"
	}
	if thought {
		head += "reasoning/correct\t"
	}
	fmt.Fprintln(w, head)
	marked := false
	for i, s := range r.Steps {
		if s.Err != "" {
			dashes := "-\t-\t-\t-\t"
			if spent {
				dashes += "-\t"
			}
			if thought {
				dashes += "-\t"
			}
			fmt.Fprintf(w, "%s\t%s%s\n", s.Step, dashes, s.Err)
			continue
		}
		repeats := max(s.Report.Repeats, 1)
		pass := fmt.Sprintf("%d/%d", s.Report.Passed, s.Report.Total)
		change := ""
		if i > 0 {
			change = fmt.Sprintf("%+d", s.Delta())
		}
		if repeats > 1 {
			runs := s.Report.PassesPerRun()
			mean := float64(s.Report.Passed) / float64(repeats)
			pass = fmt.Sprintf("%.1f/%d (%d-%d)", mean, s.Report.Distinct(), slices.Min(runs), slices.Max(runs))
			if i > 0 {
				change = fmt.Sprintf("%+.1f", float64(s.Delta())/float64(repeats))
			}
		}
		if i > 0 && !s.Resolved() {
			change = "~" + change
			marked = true
		}
		usd, sec := "-", "-"
		if d, ok := s.Report.CostPerCorrect(); ok {
			usd = dollars(d)
		}
		if t, ok := s.Report.TimePerCorrect(); ok {
			sec = fmt.Sprintf("%.2f", t.Seconds())
		}
		row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t", s.Step, pass, change, usd, sec)
		if spent {
			tokens := "-"
			if n, ok := s.Report.TokensPerCorrect(); ok {
				tokens = fmt.Sprint(n)
			}
			row += tokens + "\t"
		}
		if thought {
			think := "-"
			if n, ok := s.Report.ReasoningPerCorrect(); ok {
				think = fmt.Sprint(n)
			}
			row += think + "\t"
		}
		fmt.Fprintln(w, row)
	}
	w.Flush()
	if marked {
		b.WriteString("\n" + unresolvedNote(r) + "\n")
	}
	return b.String()
}

// unresolvedNote explains the "~" a Table puts on an unresolved change.
func unresolvedNote(r LadderReport) string {
	for _, s := range r.Steps {
		if s.Report.Repeats > 1 {
			return "~ this step's runs overlap the step before's, so the change is within the spread."
		}
	}
	return "~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it."
}

// TimePerCorrect is the wall time of every case's turns, setup included,
// over the number of cases that passed. Failed cases count in the total,
// since the run spent that time too. It reports false when nothing passed.
func (r SuiteReport) TimePerCorrect() (time.Duration, bool) {
	if r.Passed == 0 {
		return 0, false
	}
	var total time.Duration
	for _, c := range r.Cases {
		total += c.Elapsed + c.SetupElapsed
	}
	return total / time.Duration(r.Passed), true
}

// ReasoningTokens sums the reasoning tokens of every case's turns, setup
// included, over every model. Zero means no model thought, or none of the
// providers reported it (agent.Usage.ReasoningTokens).
func (r SuiteReport) ReasoningTokens() int {
	n := 0
	for _, c := range r.Cases {
		for _, u := range c.Usage {
			n += u.ReasoningTokens
		}
		for _, u := range c.SetupUsage {
			n += u.ReasoningTokens
		}
	}
	return n
}

// ReasoningPerCorrect is ReasoningTokens over the number of cases that
// passed, rounded down. Failed cases count in the total, as in
// TimePerCorrect. It reports false when nothing passed.
func (r SuiteReport) ReasoningPerCorrect() (int, bool) {
	if r.Passed == 0 {
		return 0, false
	}
	return r.ReasoningTokens() / r.Passed, true
}

// Tokens is every input and output token r's cases spent: their turns, their
// setup and their simulated users, the tokens Cost prices.
func (r SuiteReport) Tokens() int {
	n := 0
	for _, c := range r.Cases {
		for _, m := range []map[string]agent.Usage{c.Usage, c.SetupUsage, c.UserUsage} {
			for _, u := range m {
				n += u.InputTokens + u.OutputTokens
			}
		}
	}
	return n
}

// TokensPerCorrect is Tokens over the number of cases that passed, rounded
// down. Failed cases count in the total, as in TimePerCorrect. It reports
// false when nothing passed.
func (r SuiteReport) TokensPerCorrect() (int, bool) {
	if r.Passed == 0 {
		return 0, false
	}
	return r.Tokens() / r.Passed, true
}

// dollars prints d with at least four decimals, and more when d is small, so
// two significant figures show. A cheap model's cost per correct answer can
// be a few millionths of a dollar.
func dollars(d float64) string {
	places := 4
	if d > 0 {
		places = min(max(places, 1-int(math.Floor(math.Log10(d)))), 10)
	}
	return fmt.Sprintf("$%.*f", places, d)
}
