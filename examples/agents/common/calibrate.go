package common

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// Calibration is one model's run of a ladder step, K times per case, for a
// pass@1 against pass@k table (#385).
type Calibration struct {
	// Model labels the row, as Model.Label does.
	Model string
	// Step is the ladder step that ran.
	Step string
	// K is how many times each case ran.
	K int
	// Report is the step's suite report, every run of every case.
	Report eval.SuiteReport
}

// Calibrate runs a's ladder up to and including step on m, every case k
// times, and returns the report. It runs one suite rather than the steps
// before step one by one: their Configures apply in order, and the latest
// Driver among them drives the cases, as it would in the ladder. An empty step means the first.
func Calibrate(ctx context.Context, a Agent, step string, m eval.Model, k int, progress io.Writer) (Calibration, error) {
	ctx, m = withEscalations(ctx, a, m)
	l, stop, err := a.Ladder(context.WithValue(ctx, modelKey{}, m))
	if err != nil {
		return Calibration{}, err
	}
	defer stop()
	if len(l.Steps) == 0 {
		return Calibration{}, fmt.Errorf("agents: %s's ladder has no steps", a.Name)
	}
	i := 0
	if step != "" {
		if i = slices.IndexFunc(l.Steps, func(s eval.Step) bool { return s.Name == step }); i < 0 {
			names := make([]string, len(l.Steps))
			for j, s := range l.Steps {
				names[j] = s.Name
			}
			return Calibration{}, fmt.Errorf("agents: %s's ladder has no step %q. It has %s", a.Name, step, strings.Join(names, ", "))
		}
	}
	prefix := l.Steps[:i+1]
	// A Driver carries on to the steps after it, as eval.Ladder runs them,
	// so the latest one in the prefix drives the cases.
	var driver eval.Driver
	for _, s := range prefix {
		if s.Driver != nil {
			driver = s.Driver
		}
	}
	merged := eval.Step{Name: prefix[i].Name, Driver: driver, Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
		for _, s := range prefix {
			if s.Configure == nil {
				continue
			}
			next, err := s.Configure(cfg)
			if err != nil {
				return cfg, fmt.Errorf("%s: %w", s.Name, err)
			}
			cfg = next
		}
		return cfg, nil
	}}
	l.Steps = []eval.Step{merged}
	steps := a.MaxSteps
	if steps == 0 {
		steps = 8
	}
	base := agent.RunnerConfig{Provider: m.Provider, Instructions: a.Instructions, MaxSteps: steps}
	suite := eval.Suite{Config: base, ModelName: m.Name, Prices: m.Prices, Repeats: k, Concurrency: m.Concurrency, Live: m.Live, Journal: journalOf(m)}
	if progress != nil {
		fmt.Fprintf(progress, "%s on %s: calibrating %q, %d cases, %d runs each\n", a.Name, m.Label(), merged.Name, len(l.Cases), k)
		suite.OnCase = func(_ int, r eval.CaseReport) { fmt.Fprintln(progress, caseLine(r)) }
	}
	r := l.Run(ctx, suite)
	if len(r.Steps) == 0 {
		return Calibration{}, fmt.Errorf("agents: %s: the calibration step didn't run", a.Name)
	}
	if e := r.Steps[0].Err; e != "" {
		return Calibration{}, fmt.Errorf("agents: %s: %s", a.Name, e)
	}
	return Calibration{Model: m.Label(), Step: merged.Name, K: k, Report: r.Steps[0].Report}, nil
}

// calibrationKs is 1, then each power of 4 up to k, then k: 1, 4, 16 for
// k = 16.
func calibrationKs(k int) []int {
	ks := []int{1}
	for p := 4; p < k; p *= 4 {
		ks = append(ks, p)
	}
	if k > 1 {
		ks = append(ks, k)
	}
	return ks
}

// CalibrationTable is one row per calibration, and under it a row per case
// tag when the cases carry tags: pass@1, pass@k at each power of 4 up to K,
// how many cases passed in every run, in some and in none, how many runs
// were cut off at the token cap, and per-run tokens and seconds. A wide gap between pass@1 and pass@K says
// the right answer is in the model's samples, so search can find it (#395).
func CalibrationTable(cs []Calibration) string {
	if len(cs) == 0 {
		return ""
	}
	ks := calibrationKs(cs[0].K)
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	head := []string{"model", "cases"}
	for _, k := range ks {
		head = append(head, fmt.Sprintf("pass@%d", k))
	}
	head = append(head, "always", "sometimes", "never", "cut", "tokens/run", "out/run", "sec/run")
	fmt.Fprintln(tw, strings.Join(head, "\t"))
	for _, c := range cs {
		row := func(label string, keep func(eval.CaseReport) bool) {
			cells := []string{label}
			var n int
			for _, k := range ks {
				p, cases, ok := c.Report.PassAtKEstimate(k, keep)
				n = cases
				if !ok {
					cells = append(cells, "-")
					continue
				}
				cells = append(cells, fmt.Sprintf("%.2f", p))
			}
			in, out, secs, runs, cut := 0, 0, 0.0, 0, 0
			passes, tries := map[string]int{}, map[string]int{}
			var names []string
			for _, r := range c.Report.Cases {
				if keep != nil && !keep(r) {
					continue
				}
				runs++
				if tries[r.Case] == 0 {
					names = append(names, r.Case)
				}
				tries[r.Case]++
				if r.Pass {
					passes[r.Case]++
				}
				if cutOff(r.FinishReason) {
					cut++
				}
				secs += r.Elapsed.Seconds()
				for _, u := range r.Usage {
					in += u.InputTokens
					out += u.OutputTokens
				}
			}
			cells = slices.Insert(cells, 1, fmt.Sprint(n))
			always, never := 0, 0
			for _, name := range names {
				switch passes[name] {
				case tries[name]:
					always++
				case 0:
					never++
				}
			}
			cells = append(cells, fmt.Sprint(always), fmt.Sprint(len(names)-always-never), fmt.Sprint(never), fmt.Sprint(cut))
			if runs > 0 {
				cells = append(cells, fmt.Sprint((in+out)/runs), fmt.Sprint(out/runs), fmt.Sprintf("%.1f", secs/float64(runs)))
			}
			fmt.Fprintln(tw, strings.Join(cells, "\t"))
		}
		row(c.Model, nil)
		for _, tag := range tagsOf(c.Report) {
			row("  "+tag, func(r eval.CaseReport) bool { return slices.Contains(r.Tags, tag) })
		}
	}
	tw.Flush()
	return b.String()
}

// cutOff says a reply ended at the token cap. OpenAI-compatible servers,
// llama-server among them, say "length", and Anthropic says "max_tokens".
func cutOff(finish string) bool {
	return finish == "length" || finish == "max_tokens"
}

// tagsOf is every tag r's cases carry, in first-seen order.
func tagsOf(r eval.SuiteReport) []string {
	var out []string
	for _, c := range r.Cases {
		for _, t := range c.Tags {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}
