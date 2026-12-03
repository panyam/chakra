package wordprob

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/panyam/chakra/eval"
)

// The steps a sweep replays: the worker alone, and the lead alone.
const (
	workerStep = "worker, chain of thought"
	leadStep   = "lead, chain of thought"
)

// sweepShares are the fractions of runs a sweep sends to the lead, one
// threshold row each.
var sweepShares = []float64{0.2, 0.3, 0.4, 0.5, 0.6}

// A score rates how sure the worker was of one run. Higher means surer. ok
// is false when the run has nothing to score, such as no logprobs.
type score struct {
	name string
	// op is how the gate compares, as the ladder's step names write it.
	op string
	of func(eval.CaseReport) (float64, bool)
	// show turns a score back into the threshold a gate writes.
	show func(float64) string
}

var sweepScores = []score{
	{"reply mean logprob", "<", func(r eval.CaseReport) (float64, bool) {
		return r.Logprobs.Mean, r.Logprobs.Tokens > 0
	}, func(v float64) string { return fmt.Sprintf("%.3f", v) }},
	{"reply min logprob", "<", func(r eval.CaseReport) (float64, bool) {
		return r.Logprobs.Min, r.Logprobs.Tokens > 0
	}, func(v float64) string { return fmt.Sprintf("%.2f", v) }},
	{"reply length", ">", func(r eval.CaseReport) (float64, bool) {
		n := 0
		for _, u := range r.Usage {
			n += u.OutputTokens
		}
		return -float64(n), n > 0
	}, func(v float64) string { return fmt.Sprintf("%.0f tokens", -v) }},
}

// pair is one run of one case on the worker alone and on the lead alone.
type pair struct{ worker, lead eval.CaseReport }

// Sweep replays the cascade over a finished cascade ladder's journal (#467).
// A gate keeps the worker's answer when its score clears a threshold, and
// otherwise takes the lead's answer from the lead's own step, on the same
// case and repeat. So a threshold can be tried without running anything.
//
// For each score it prints its AUROC, how often it ranks a run the worker
// got right above one it got wrong, where 0.5 is a coin flip. Then for
// each share of runs sent to the lead, it prints the threshold, the
// replayed pass rate, and the lead's cost from prices. The replay uses the
// lead's answers from its own step, so it differs from a live cascade arm
// by the lead's run-to-run spread.
func Sweep(runs map[eval.JournalKey]eval.CaseReport, prices eval.Prices) (string, error) {
	byModel := map[string][]pair{}
	for k, w := range runs {
		if k.Step != workerStep {
			continue
		}
		lk := k
		lk.Step = leadStep
		if l, ok := runs[lk]; ok {
			byModel[k.Model] = append(byModel[k.Model], pair{w, l})
		}
	}
	if len(byModel) == 0 {
		return "", fmt.Errorf("wordprob: the journal has no case run in both %q and %q", workerStep, leadStep)
	}
	var b strings.Builder
	for _, model := range slices.Sorted(maps.Keys(byModel)) {
		sweepOne(&b, model, byModel[model], prices)
	}
	return b.String(), nil
}

func sweepOne(b *strings.Builder, model string, ps []pair, prices eval.Prices) {
	repeats := map[int]bool{}
	for _, p := range ps {
		repeats[p.worker.Run] = true
	}
	per := float64(len(repeats))
	cases := float64(len(ps)) / per
	fmt.Fprintf(b, "wordprob cascade sweep on %s: %d runs\n", model, len(ps))

	alone := func(lead bool) string {
		pass, cost, priced := 0, 0.0, true
		for _, p := range ps {
			r := p.worker
			if lead {
				r = p.lead
				c, ok := prices.Cost(r.Usage)
				cost, priced = cost+c, priced && ok
			}
			if r.Pass {
				pass++
			}
		}
		return fmt.Sprintf("%.1f/%.0f\t%s", float64(pass)/per, cases, usd(cost, priced && lead))
	}

	w := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "score\tAUROC\t")
	var scored []score
	for _, s := range sweepScores {
		a, ok := auroc(ps, s)
		if !ok {
			fmt.Fprintf(w, "%s\t-\t\n", s.name)
			continue
		}
		scored = append(scored, s)
		fmt.Fprintf(w, "%s\t%.2f\t\n", s.name, a)
	}
	w.Flush()
	b.WriteString("\n")

	w = tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "escalate when\tsent to lead\tpass\tlead cost\t")
	fmt.Fprintf(w, "never\t0/%d\t%s\t\n", len(ps), alone(false))
	for _, s := range scored {
		last := -1
		for _, share := range sweepShares {
			floor := threshold(ps, s, share)
			sent, pass, cost, priced := 0, 0, 0.0, true
			for _, p := range ps {
				r := p.worker
				if v, ok := s.of(p.worker); !ok || v < floor {
					sent++
					r = p.lead
					c, ok := prices.Cost(r.Usage)
					cost, priced = cost+c, priced && ok
				}
				if r.Pass {
					pass++
				}
			}
			// Tied scores can leave two shares on one threshold. Print it
			// once.
			if sent == last {
				continue
			}
			last = sent
			fmt.Fprintf(w, "%s %s %s\t%d/%d\t%.1f/%.0f\t%s\t\n", s.name, s.op, s.show(floor), sent, len(ps), float64(pass)/per, cases, usd(cost, priced))
		}
	}
	fmt.Fprintf(w, "always\t%d/%d\t%s\t\n", len(ps), len(ps), alone(true))
	w.Flush()
}

func usd(v float64, ok bool) string {
	if !ok {
		return "-"
	}
	return fmt.Sprintf("$%.4f", v)
}

// threshold is the score below which about share of the runs fall.
func threshold(ps []pair, s score, share float64) float64 {
	var vs []float64
	for _, p := range ps {
		if v, ok := s.of(p.worker); ok {
			vs = append(vs, v)
		}
	}
	slices.Sort(vs)
	i := min(int(share*float64(len(vs))), len(vs)-1)
	return vs[i]
}

// auroc is how often s rates a right run above a wrong one, counting a tie
// as half. It is false when no run has a score, or the runs are all right
// or all wrong.
func auroc(ps []pair, s score) (float64, bool) {
	type run struct {
		v     float64
		right bool
	}
	var rs []run
	for _, p := range ps {
		if v, ok := s.of(p.worker); ok {
			rs = append(rs, run{v, p.worker.Pass})
		}
	}
	slices.SortFunc(rs, func(a, b run) int { return cmp.Compare(a.v, b.v) })
	// Rank-sum: each right run beats the wrong runs below it.
	wrong, right, wins := 0, 0, 0.0
	for i := 0; i < len(rs); {
		j := i
		tw, tr := 0, 0
		for ; j < len(rs) && rs[j].v == rs[i].v; j++ {
			if rs[j].right {
				tr++
			} else {
				tw++
			}
		}
		wins += float64(tr) * (float64(wrong) + float64(tw)/2)
		wrong += tw
		right += tr
		i = j
	}
	if wrong == 0 || right == 0 {
		return 0, false
	}
	return wins / float64(wrong*right), true
}
