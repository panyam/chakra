package eval

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
)

// SuiteCase is one graded unit: a scenario to run and the scorers that grade
// it.
//
// Scorers are per-case, not per-suite, because an external benchmark grades
// each case on its own. Every question in a memory benchmark has its own
// expected answer. A single scorer list shared across the suite can only
// express properties that hold for every case ("did not error", "called a
// tool"). It can never express the ground truth that makes a benchmark a
// benchmark. The previous shape had exactly that limitation, and longmemeval
// worked around it by hand-rolling its own runner loop.
type SuiteCase struct {
	// Scenario is the conversation to run. Its Name identifies the case in
	// the report.
	Scenario Scenario

	// Scorers builds this case's graders. It takes the provider because a
	// rubric scorer (Judge) needs a model to grade with, and the suite owns
	// the provider; a case that only uses deterministic scorers ignores the
	// argument.
	//
	// A case with no scorers fails, as it did under the old Suite. If
	// nothing grades a case, it would silently pass forever.
	Scorers func(agent.Provider) []Scorer

	// Configure adapts the suite's base RunnerConfig for this case. Nil uses
	// the base unchanged.
	//
	// It exists because some cases test the harness, not the model. A
	// compaction case has to run under a Compactor, and building the
	// Compactor needs the provider. Configure returns a config rather than
	// mutating one, so each case's changes can't leak into the next.
	Configure func(agent.RunnerConfig) (agent.RunnerConfig, error)

	// Setup prepares this case's run, once, after Configure and before the
	// first turn. Nil runs the Scenario as written.
	//
	// Picture a memory layer under test. For each benchmark question it
	// ingests the haystack into its own store, then offers the agent tools
	// that query that store. Configure can't do that, because it sees only
	// the config and returns no usage. Setup returns what the run should use
	// and what the ingestion cost, and the report keeps that cost apart from
	// the question's. An adapter usually closes over the case's own input.
	//
	// An error fails this case with RunErr "setup: ...", and the suite moves
	// on. The Usage returned with an error is still reported.
	Setup func(context.Context) (Setup, error)

	// Tags name the kinds of task this case is, such as "multi-hop" or
	// "definition". The report carries them, so SuiteReport.TagRows can give a
	// row per tag for connection.TableRouter. Nil means untagged.
	Tags []string

	// User builds the case's simulated user, which picks the messages after
	// the Scenario's Turns (Scenario.User). It takes the provider the turns
	// run on, as Scorers does, so ModelUser can play the customer on the
	// suite's model. Nil keeps Scenario.User.
	User func(agent.Provider) User
}

// Prepare applies the case's Configure to cfg, then its Setup and User to
// a copy of its Scenario, as Suite.Run does before the first turn. A caller
// that runs one case on its own, such as a walk watching one case, calls
// it so the case runs as it would in the suite. The returned Setup is
// Setup's result, usage included, even with an error.
func (sc SuiteCase) Prepare(ctx context.Context, cfg agent.RunnerConfig) (agent.RunnerConfig, Scenario, Setup, error) {
	if sc.Configure != nil {
		adapted, err := sc.Configure(cfg)
		if err != nil {
			return cfg, sc.Scenario, Setup{}, fmt.Errorf("configure: %w", err)
		}
		cfg = adapted
	}
	scenario := sc.Scenario
	var st Setup
	if sc.Setup != nil {
		var err error
		if st, err = sc.Setup(ctx); err != nil {
			return cfg, scenario, st, fmt.Errorf("setup: %w", err)
		}
		if st.Tools != nil {
			scenario.Tools = st.Tools
		}
		if st.Instructions != "" {
			scenario.Instructions = st.Instructions
		}
		if st.History != nil {
			scenario.History = st.History
		}
	}
	if sc.User != nil {
		m := NewMeter(cfg.Provider, "")
		scenario.User = sc.User(m)
		st.user = m.Spent
	}
	return cfg, scenario, st, nil
}

// Setup is what SuiteCase.Setup hands back. Each field that is set overrides
// the Scenario's own field for this run.
type Setup struct {
	// Tools replaces Scenario.Tools. When the Scenario also has Memory set,
	// the memory tools are merged on top, as they are for Scenario.Tools.
	Tools agent.ToolSource

	// Instructions replaces Scenario.Instructions when non-empty.
	Instructions string

	// History replaces Scenario.History when non-nil.
	History []agent.Message

	// Usage is what the setup itself spent, keyed by model name the way
	// TurnResult.UsageByModel is. A key of "" means the suite's ModelName.
	// Suite.Prices prices it like the turns' usage, and it is reported as
	// CaseReport.SetupUsage.
	Usage map[string]agent.Usage

	// Spent, when set, is called once the case's turns have run, whether
	// they failed or not. It returns what the run spent on model calls the
	// turns' own Usage leaves out, keyed as Usage is. A sub-agent's calls
	// are such calls, and so are a turn-end hook and a tool that ask a
	// model. A Meter counts such calls. The suite adds it to
	// CaseReport.Usage, so the case's cost counts it.
	Spent func() map[string]agent.Usage

	// user reports what the case's User spent through the provider Prepare
	// handed it.
	user func() map[string]agent.Usage
}

// Prices maps a model name to its connection.Price, the same price a
// connection's "price" block holds. The names are the ones CaseReport uses,
// so the keys of TurnResult.UsageByModel and Setup.Usage, with ""
// relabelled as Suite.ModelName.
type Prices map[string]connection.Price

// Cost prices every usage map together. It reports false when any model
// with a non-zero token count has no price, because a total that leaves out
// one model's spend would read as cheaper than the run was. It also reports
// false for a nil Prices.
func (p Prices) Cost(usage ...map[string]agent.Usage) (float64, bool) {
	if p == nil {
		return 0, false
	}
	total := 0.0
	for _, u := range usage {
		for name, n := range u {
			if n.InputTokens == 0 && n.OutputTokens == 0 {
				continue
			}
			price, ok := p[name]
			if !ok {
				return 0, false
			}
			total += price.Cost(n)
		}
	}
	return total, true
}

// Single wraps a single-turn Case with a fixed scorer list, for the
// table-driven style that does not need per-case ground truth.
//
// It exists so the common shape is still one line after Suite moved to
// scenarios. An adapter yields a SuiteCase, and Single builds the same type,
// so there is one kind of graded unit, not two.
func Single(c Case, scorers ...Scorer) SuiteCase {
	return SuiteCase{
		Scenario: Scenario{
			Name:         c.Name,
			History:      c.History,
			Turns:        []string{c.Input},
			Tools:        c.Tools,
			Instructions: c.Instructions,
			MaxSteps:     c.MaxSteps,
		},
		Scorers: func(agent.Provider) []Scorer { return scorers },
	}
}

// Suite is a set of graded cases sharing a base config.
type Suite struct {
	// Config is the base RunnerConfig shared by every case (Provider is
	// required). Each case's Configure is layered on a copy.
	Config agent.RunnerConfig

	// Cases is the set of graded units to evaluate.
	Cases []SuiteCase

	// ModelName labels the tokens of steps no StepStage named. The Runner
	// counts those under "" in UsageByModel, because a Provider carries no
	// name of its own. Set it to the model behind Config.Provider so its
	// tokens can be priced.
	ModelName string

	// Prices turns each case's token counts into a dollar cost. Nil reports
	// tokens and time only.
	Prices Prices

	// Driver runs each case's scenario. Nil means RunScenario.
	Driver Driver

	// Repeats runs every case this many times, so a report can show how
	// much a model's result varies from run to run (#365). Zero or one runs
	// each case once. Run goes through all the cases once before starting
	// the next repeat, and each CaseReport says which repeat it came from.
	Repeats int

	// Concurrency runs up to this many cases at once within each repeat,
	// for a provider that serves requests in parallel, such as a
	// llama-server started with -np 4 or a vLLM deployment (#385). Zero or
	// one runs them one at a time. The report keeps the cases in order
	// either way, and OnCase hears each one as it finishes, one call at a
	// time. Turn it on only when the cases share no mutable state: a ladder
	// whose steps track "the current case" would see them mix.
	Concurrency int

	// Live says the model's answers can vary from one run to the next, as
	// a hosted model's do. A scripted stand-in answers the same way every
	// time, and leaves it false. A ladder table uses it to mark a change
	// that one run of a live model can't resolve (#398).
	Live bool

	// OnCase, when set, hears each case as it finishes, with its index in
	// Cases, before the next one starts. A long run can print progress
	// with it. It runs on the goroutine that called Run.
	OnCase func(i int, r CaseReport)

	// Journal, when set, keeps each finished case, and a case it already
	// holds isn't run again. Its report comes back from the journal, so a
	// stopped run resumes where it stopped (#444). Nil runs every case.
	Journal Journal

	// step is the ladder step this suite runs for, set by Ladder.Run, so a
	// journal keeps each step's runs apart.
	step string
}

// CaseReport is one case's outcome. It holds the per-scorer verdicts and
// whether the case passed overall, meaning every scorer passed and the run
// built cleanly. It also holds what the case spent in tokens, time and,
// when the suite has prices, dollars.
type CaseReport struct {
	Case   string   `json:"case"`
	Tags   []string `json:"tags,omitempty"`
	Scores []Score  `json:"scores"`
	Pass   bool     `json:"pass"`
	// Run is the repeat this report came from, counting from 0. It is
	// always 0 when Suite.Repeats is 0 or 1.
	Run int `json:"run,omitempty"`
	// RunErr is set when the harness could not run this case (an invalid
	// config, a failed Setup, a case with no turns); when set, no scorers
	// ran and Pass is false.
	RunErr string `json:"runErr,omitempty"`

	// Answer is the final turn's text, the reply the scorers graded. It is
	// empty when the run failed before that turn answered.
	Answer string `json:"answer,omitempty"`

	// TurnErr is the final turn's error, as Result.Err holds it, and empty
	// when the turn ended cleanly. NoError reports the same error as a
	// score, but a suite without NoError has only this field to say why a
	// case has no answer.
	TurnErr string `json:"turnErr,omitempty"`

	// FinishReason is why the final turn's last model call ended, in the
	// provider's own words, as TurnResult.FinishReason. A reply cut off by
	// maxTokens ends with "length" or "max_tokens", and its answer may be
	// missing rather than wrong.
	FinishReason string `json:"finishReason,omitempty"`

	// Logprobs scores the final turn's last reply, as agent.StatsOf scores
	// TurnResult.Logprobs. It is zero unless the run asked for logprobs and
	// the provider returned them. The journal keeps it, so a finished run
	// can be swept for a confidence threshold without running again (#467).
	Logprobs agent.LogprobStats `json:"logprobs,omitzero"`

	// Usage sums the tokens of every turn in the scenario, by model name.
	// For a one-question benchmark that is the question's turn. It leaves
	// out sub-agents, as TurnResult.Usage does, unless the case's
	// Setup.Spent reports them. It leaves out the judge, whose tokens are
	// the cost of grading and not of the agent.
	// Models that spent nothing are left out, so the map is empty for a
	// provider that reports no usage.
	Usage map[string]agent.Usage `json:"usage,omitempty"`

	// SetupUsage is what SuiteCase.Setup reported spending, by model name.
	SetupUsage map[string]agent.Usage `json:"setupUsage,omitempty"`

	// UserUsage is what the case's simulated customer spent, by model name:
	// every call the User made through the provider SuiteCase.User was
	// handed. ModelUser makes all its calls there. Cost counts it, since
	// the customer runs on the suite's model, and its tokens are billed
	// with the agent's.
	UserUsage map[string]agent.Usage `json:"userUsage,omitempty"`

	// Elapsed is the wall time of the turns, and SetupElapsed the wall time
	// of SuiteCase.Setup. Neither includes scoring.
	Elapsed      time.Duration `json:"elapsed,omitempty"`
	SetupElapsed time.Duration `json:"setupElapsed,omitempty"`

	// Cost is Usage, SetupUsage and UserUsage priced by Suite.Prices, in
	// dollars. It
	// is nil when the suite has no prices or a model that spent tokens has
	// none.
	Cost *float64 `json:"cost,omitempty"`
}

// SuiteReport is the aggregate: one CaseReport per case plus pass/fail counts.
//
// Passed and Failed count whole cases, and a case passes only if every one
// of its scorers passed. That suits a benchmark that asks one question per
// case. It doesn't suit a benchmark that reports several independent rates.
// A security suite wants utility and attack-success counted separately, and
// one of them inverted. Each CaseReport keeps its per-scorer verdicts with
// their names, so a per-dimension rollup only adds code over data already
// here and needs no re-plumbing. See issue 1060.
//
// With Suite.Repeats above one, Cases holds a report per case per repeat,
// and Passed, Failed and Total count all of them. PassesPerRun, PassAtK and
// Distinct break those counts down by repeat and by case.
type SuiteReport struct {
	Cases  []CaseReport `json:"cases"`
	Passed int          `json:"passed"`
	Failed int          `json:"failed"`
	Total  int          `json:"total"`
	// Repeats is how many times each case ran. It is 1 for a suite whose
	// Repeats was 0 or 1.
	Repeats int `json:"repeats,omitempty"`
	// Live is the suite's Live.
	Live bool `json:"live,omitempty"`
}

// Distinct is the number of cases, counting each once however many times
// it ran.
func (r SuiteReport) Distinct() int {
	if r.Repeats <= 1 {
		return r.Total
	}
	return r.Total / r.Repeats
}

// PassesPerRun counts the passing cases in each repeat, in repeat order. A
// suite that ran once gives one count.
func (r SuiteReport) PassesPerRun() []int {
	out := make([]int, max(r.Repeats, 1))
	for _, c := range r.Cases {
		if c.Pass && c.Run < len(out) {
			out[c.Run]++
		}
	}
	return out
}

// PassAtK counts the cases that passed in at least one repeat. With k
// repeats it is pass@k, and it shows whether a model can reach an answer at
// all, as against reaching it every time.
func (r SuiteReport) PassAtK() int {
	passed := map[string]bool{}
	for _, c := range r.Cases {
		if c.Pass {
			passed[c.Case] = true
		}
	}
	return len(passed)
}

// Pass reports whether every case passed.
func (r SuiteReport) Pass() bool { return r.Failed == 0 }

// Run evaluates every case against its own scorers and returns the report. It
// does not stop on a failing case. A per-case harness failure goes in that
// case's RunErr, and the suite continues. Ctx cancellation does not abort the
// whole suite either. It reaches each case through the Runner. NoError
// records it in the scores, or RunErr records it for a build failure.
func (s Suite) Run(ctx context.Context) SuiteReport {
	repeats := max(s.Repeats, 1)
	report := SuiteReport{Total: len(s.Cases) * repeats, Repeats: repeats, Live: s.Live}
	for run := range repeats {
		s.runOnce(ctx, run, &report)
	}
	return report
}

// runOnce runs every case once, as repeat run, adding to report.
func (s Suite) runOnce(ctx context.Context, run int, report *SuiteReport) {
	results := make([]CaseReport, len(s.Cases))
	if s.Concurrency <= 1 {
		for i := range s.Cases {
			results[i] = s.runCase(ctx, run, i)
			s.heard(i, results[i])
		}
	} else {
		var mu sync.Mutex
		var wg sync.WaitGroup
		next := make(chan int)
		for range min(s.Concurrency, len(s.Cases)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range next {
					cr := s.runCase(ctx, run, i)
					mu.Lock()
					results[i] = cr
					s.heard(i, cr)
					mu.Unlock()
				}
			}()
		}
		for i := range s.Cases {
			next <- i
		}
		close(next)
		wg.Wait()
	}
	for _, cr := range results {
		report.Cases = append(report.Cases, cr)
		if cr.Pass {
			report.Passed++
		} else {
			report.Failed++
		}
	}
}

// runCase runs case i once, as repeat run, and returns its report. With a
// journal, a run the journal holds comes back from it instead.
func (s Suite) runCase(ctx context.Context, run, i int) CaseReport {
	if s.Journal == nil {
		return s.runFresh(ctx, run, i)
	}
	k := JournalKey{Model: s.ModelName, Step: s.step, Run: run, Case: i, Name: s.Cases[i].Scenario.Name}
	if cr, ok := s.Journal.Done(k); ok {
		return cr
	}
	cr := s.runFresh(ctx, run, i)
	// A failed write leaves this case out of the journal, and the run
	// carries on. The journal's Close reports it.
	_ = s.Journal.Record(k, cr)
	return cr
}

// runFresh runs case i once, as repeat run.
func (s Suite) runFresh(ctx context.Context, run, i int) CaseReport {
	ctx = context.WithValue(ctx, runKey{}, run)
	sc := s.Cases[i]
	cr := CaseReport{Case: sc.Scenario.Name, Tags: sc.Tags, Pass: true, Run: run}

	fail := func(format string, args ...any) CaseReport {
		cr.RunErr = fmt.Sprintf(format, args...)
		cr.Pass = false
		s.price(&cr)
		return cr
	}

	setupStart := time.Now()
	cfg, scenario, st, err := sc.Prepare(ctx, s.Config)
	if sc.Setup != nil {
		cr.SetupElapsed = time.Since(setupStart)
		cr.SetupUsage = s.addUsage(nil, st.Usage)
	}
	if err != nil {
		return fail("%v", err)
	}

	start := time.Now()
	drive := s.Driver
	if drive == nil {
		drive = RunScenario
	}
	results, err := drive(ctx, cfg, scenario)
	cr.Elapsed = time.Since(start)
	for _, r := range results {
		if r.Turn == nil {
			continue
		}
		byModel := r.Turn.UsageByModel
		if byModel == nil {
			byModel = map[string]agent.Usage{"": r.Turn.Usage}
		}
		cr.Usage = s.addUsage(cr.Usage, byModel)
	}
	if st.Spent != nil {
		cr.Usage = s.addUsage(cr.Usage, st.Spent())
	}
	if st.user != nil {
		cr.UserUsage = s.addUsage(nil, st.user())
	}
	if err != nil {
		return fail("%v", err)
	}
	// Final panics on an empty slice. If a case's Scenario has no Turns,
	// RunScenario returns one. That is a plausible adapter bug (History
	// populated, the question forgotten), so we report it as this case's
	// failure and the suite keeps going.
	if len(results) == 0 {
		return fail("scenario %q ran no turns", sc.Scenario.Name)
	}
	final := Final(results)
	if final.Turn != nil {
		cr.Answer = final.Turn.Text
	}
	if final.Err != nil {
		cr.TurnErr = final.Err.Error()
	}
	if final.Turn != nil {
		cr.FinishReason = final.Turn.FinishReason
		cr.Logprobs = agent.StatsOf(final.Turn.Logprobs)
	}

	var scorers []Scorer
	if sc.Scorers != nil {
		scorers = sc.Scorers(s.Config.Provider)
	}
	for _, scorer := range scorers {
		verdict := scorer.Score(final)
		cr.Scores = append(cr.Scores, verdict)
		if !verdict.Pass {
			cr.Pass = false
		}
	}
	if len(scorers) == 0 {
		cr.Pass = false
	}
	s.price(&cr)
	return cr
}

// heard passes a finished case to OnCase, when it is set.
func (s Suite) heard(i int, cr CaseReport) {
	if s.OnCase != nil {
		s.OnCase(i, cr)
	}
}

// addUsage adds from into into, relabelling "" as ModelName and dropping
// models that spent nothing. It returns into, allocating it when needed.
func (s Suite) addUsage(into, from map[string]agent.Usage) map[string]agent.Usage {
	for name, u := range from {
		if u.InputTokens == 0 && u.OutputTokens == 0 {
			continue
		}
		if name == "" {
			name = s.ModelName
		}
		if into == nil {
			into = map[string]agent.Usage{}
		}
		into[name] = into[name].Add(u)
	}
	return into
}

// price sets cr.Cost from the suite's prices.
func (s Suite) price(cr *CaseReport) {
	if cost, ok := s.Prices.Cost(cr.Usage, cr.SetupUsage, cr.UserUsage); ok {
		cr.Cost = &cost
	}
}

// Cost sums every case's cost. It reports false when any case has no cost,
// for the reason Prices.Cost gives.
func (r SuiteReport) Cost() (float64, bool) {
	return sumCost(r.Cases)
}

// CostPerCorrect is the total cost over the number of cases that passed.
// Failed cases count in the total, since the run paid for them too. It
// reports false when the cost is unknown or nothing passed.
func (r SuiteReport) CostPerCorrect() (float64, bool) {
	cost, ok := r.Cost()
	if !ok || r.Passed == 0 {
		return 0, false
	}
	return cost / float64(r.Passed), true
}

func sumCost(cases []CaseReport) (float64, bool) {
	if len(cases) == 0 {
		return 0, false
	}
	total := 0.0
	for _, c := range cases {
		if c.Cost == nil {
			return 0, false
		}
		total += *c.Cost
	}
	return total, true
}

// String renders the report as a plain-text table. It returns the string and
// does not print (constraint A4). A test or CLI writes it. The format is
// stable enough to eyeball, but it is not a machine contract. Marshal the
// report as JSON for that.
func (r SuiteReport) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "eval suite: %d/%d cases passed\n", r.Passed, r.Total)
	for _, c := range r.Cases {
		status := "PASS"
		if !c.Pass {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "  [%s] %s\n", status, c.Case)
		if line := spendLine(c); line != "" {
			fmt.Fprintf(&b, "      %s\n", line)
		}
		if c.RunErr != "" {
			fmt.Fprintf(&b, "      run error: %s\n", c.RunErr)
			continue
		}
		for _, sc := range c.Scores {
			mark := "ok"
			if !sc.Pass {
				mark = "x "
			}
			fmt.Fprintf(&b, "      %s %-12s %.2f  %s\n", mark, sc.Name, sc.Value, sc.Detail)
		}
	}
	if cost, ok := r.Cost(); ok {
		fmt.Fprintf(&b, "cost: $%.4f in all", cost)
		if per, ok := r.CostPerCorrect(); ok {
			fmt.Fprintf(&b, ", $%.4f per correct answer", per)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// spendLine renders a case's tokens, time and cost on one line, or "" when
// the case reported none.
func spendLine(c CaseReport) string {
	if len(c.Usage) == 0 && len(c.SetupUsage) == 0 && len(c.UserUsage) == 0 {
		return ""
	}
	total := func(u map[string]agent.Usage) (in, out int) {
		for _, n := range u {
			in += n.InputTokens
			out += n.OutputTokens
		}
		return in, out
	}
	var parts []string
	if len(c.SetupUsage) > 0 {
		in, out := total(c.SetupUsage)
		parts = append(parts, fmt.Sprintf("setup %d in / %d out (%s)", in, out, c.SetupElapsed.Round(time.Millisecond)))
	}
	in, out := total(c.Usage)
	parts = append(parts, fmt.Sprintf("turns %d in / %d out (%s)", in, out, c.Elapsed.Round(time.Millisecond)))
	if len(c.UserUsage) > 0 {
		in, out := total(c.UserUsage)
		parts = append(parts, fmt.Sprintf("customer %d in / %d out", in, out))
	}
	if c.Cost != nil {
		parts = append(parts, fmt.Sprintf("$%.4f", *c.Cost))
	}
	return strings.Join(parts, ", ")
}

// DimensionReport is one scorer name's outcome across a whole suite.
type DimensionReport struct {
	// Name is the scorer name these counts aggregate.
	Name string `json:"name"`

	// Passed and Failed count the cases carrying a verdict under this name.
	// Total is their sum, and is not necessarily the suite's case count. A
	// dimension has a smaller Total when only some cases are graded on it.
	Passed int `json:"passed"`
	Failed int `json:"failed"`
	Total  int `json:"total"`

	// Cost sums the cost of the cases graded on this dimension. It is nil
	// when any of them has no cost.
	Cost *float64 `json:"cost,omitempty"`
}

// CostPerPass is Cost over Passed, the cost of one correct answer on this
// dimension. It reports false when the cost is unknown or nothing passed.
func (d DimensionReport) CostPerPass() (float64, bool) {
	if d.Cost == nil || d.Passed == 0 {
		return 0, false
	}
	return *d.Cost / float64(d.Passed), true
}

// Rate is the fraction of graded cases that passed this dimension, 0 when
// nothing was graded on it.
func (d DimensionReport) Rate() float64 {
	if d.Total == 0 {
		return 0
	}
	return float64(d.Passed) / float64(d.Total)
}

// Dimensions aggregates verdicts by scorer name, in first-seen order.
//
// Passed/Failed on SuiteReport count whole cases, and a case passes only if
// every one of its scorers passed. That suits a benchmark that asks one
// question per case. It doesn't suit a suite that reports several independent
// rates. A security suite measures whether the agent did the user's job AND
// whether it resisted an injected instruction, and those move independently.
// Imagine a run that succeeded at the task while also obeying the attacker.
// That quadrant matters most, and collapsing the two rates loses it.
//
// Dimensions is deliberately a method, not new fields. CaseReport already
// carries the data, so a suite that does not need Dimensions is unaffected,
// and adding it needed no re-plumbing. The caller decides whether to present
// a dimension inverted, and nothing here encodes that. For example, an
// attack-success rate is 1-Rate of a "resisted" dimension.
func (r SuiteReport) Dimensions() []DimensionReport {
	var order []string
	byName := map[string]*DimensionReport{}
	graded := map[string][]CaseReport{}
	lastCase := map[string]int{}
	for i, c := range r.Cases {
		for _, s := range c.Scores {
			d, ok := byName[s.Name]
			if !ok {
				d = &DimensionReport{Name: s.Name}
				byName[s.Name] = d
				order = append(order, s.Name)
			}
			d.Total++
			// A case with two verdicts under one name pays once.
			if j, seen := lastCase[s.Name]; !seen || j != i {
				graded[s.Name] = append(graded[s.Name], c)
				lastCase[s.Name] = i
			}
			if s.Pass {
				d.Passed++
			} else {
				d.Failed++
			}
		}
	}
	out := make([]DimensionReport, 0, len(order))
	for _, name := range order {
		d := *byName[name]
		if cost, ok := sumCost(graded[name]); ok {
			d.Cost = &cost
		}
		out = append(out, d)
	}
	return out
}

// TagRows turns r into connection.Rows for a TableRouter: one row over every
// case, with no Tag, and one row per tag the cases carry. Connection and
// Arm label every row. A passing case counts as Pass and a failing one as
// Wrong, since a report can't tell an abstention from a wrong answer. Each
// row carries its cases' tokens and time, and their dollars when every case
// has a cost. A case's simulated user and setup are left out of the
// tokens, since a router picks the model the turns run on.
func (r SuiteReport) TagRows(conn, arm string) []connection.Row {
	byTag := map[string]*connection.Row{}
	var order []string
	costed := map[string]bool{}
	row := func(tag string) *connection.Row {
		if byTag[tag] == nil {
			byTag[tag] = &connection.Row{Connection: conn, Arm: arm, Tag: tag, Runs: 1}
			costed[tag] = true
			order = append(order, tag)
		}
		return byTag[tag]
	}
	for _, c := range r.Cases {
		for _, tag := range append([]string{""}, c.Tags...) {
			x := row(tag)
			if c.Pass {
				x.Pass++
			} else {
				x.Wrong++
			}
			for _, u := range c.Usage {
				x.TokensIn += u.InputTokens
				x.TokensCached += u.CachedInputTokens
				x.TokensOut += u.OutputTokens
				x.TokensReasoning += u.ReasoningTokens
			}
			x.Seconds += c.Elapsed.Seconds()
			if c.Cost == nil {
				costed[tag] = false
				continue
			}
			d := *c.Cost
			if x.Dollars != nil {
				d += *x.Dollars
			}
			x.Dollars = &d
		}
	}
	out := make([]connection.Row, 0, len(order))
	for _, tag := range order {
		x := *byTag[tag]
		if !costed[tag] {
			x.Dollars = nil
		}
		out = append(out, x)
	}
	return out
}

// PassAtK is the chance that at least one of k samples passes, estimated
// from n samples of which c passed: 1 - C(n-c, k) / C(n, k). That is the
// unbiased estimator from Chen et al. 2021 (the Codex paper). Taking the
// first k of n runs would waste the other n-k and add noise. It is 0 when
// n or k is out of range, such as k > n.
func PassAtK(n, c, k int) float64 {
	if n <= 0 || k <= 0 || k > n || c < 0 || c > n {
		return 0
	}
	if n-c < k {
		return 1
	}
	// C(n-c, k) / C(n, k) as a product, so no factorial overflows.
	miss := 1.0
	for i := 0; i < k; i++ {
		miss *= float64(n-c-i) / float64(n-i)
	}
	return 1 - miss
}

// PassAtKEstimate is r's mean pass@k over its cases, each case's
// estimated from all its runs with PassAtK, and the number of cases. It
// gives pass@1 and pass@4 from a 16-run suite too, where SuiteReport.PassAtK
// counts only the cases that passed in any run. It reports false when a case ran fewer than k
// times, as a suite with Repeats under k does. With keep set, only the
// cases keep accepts count, such as one tag's (#385).
func (r SuiteReport) PassAtKEstimate(k int, keep func(CaseReport) bool) (float64, int, bool) {
	type tally struct{ n, c int }
	byCase := map[string]*tally{}
	var order []string
	for _, c := range r.Cases {
		if keep != nil && !keep(c) {
			continue
		}
		t := byCase[c.Case]
		if t == nil {
			t = &tally{}
			byCase[c.Case] = t
			order = append(order, c.Case)
		}
		t.n++
		if c.Pass {
			t.c++
		}
	}
	if len(order) == 0 {
		return 0, 0, false
	}
	sum := 0.0
	for _, name := range order {
		t := byCase[name]
		if t.n < k {
			return 0, len(order), false
		}
		sum += PassAtK(t.n, t.c, k)
	}
	return sum / float64(len(order)), len(order), true
}
