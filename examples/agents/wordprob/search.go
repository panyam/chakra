package wordprob

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/think"
)

// stepInstructions asks for one line of working at a time, so the search
// can check and rank each line before it builds on it. It gives no example
// equation. An earlier prompt took one from the first GSM8K problem, and 1.7B
// copied it into the first line of other problems (#392).
const stepInstructions = "Solve the word problem one step at a time. Reply with only the next step, as one line, using numbers from the problem or the steps so far, and writing any arithmetic as an equation that ends with \"= <result>\". When the steps so far give the answer, reply with one line of the form \"Answer: <number>\" instead, with the number alone: no units, no commas."

// judgeInstructions asks whether the newest line holds up.
const judgeInstructions = "You check one step of a solution to a word problem. Reply yes if the last step is correct and follows from the problem and the steps before it. Otherwise reply no. Reply with the one word."

// The search's shape: each expansion proposes branch next lines, a beam
// keeps width partial solutions per level, a solution runs to at most
// maxLines lines, and a problem gets at most maxNodes checked lines.
const (
	branch   = 3
	width    = 2
	maxLines = 10
	maxNodes = 30
)

// searchKit holds a search's three runners and adds up every call's
// usage, so tokens per correct answer counts the whole search. The
// expander writes the next line, the judge says whether a line is right,
// and the finisher completes a partial solution with the chain-of-thought
// prompt.
type searchKit struct {
	expander, judge, finisher *agent.Runner
	problem                   string
	seeded                    bool

	mu    sync.Mutex
	spent agent.Usage
	last  *agent.TurnResult
}

func newSearchKit(cfg agent.RunnerConfig, s eval.Scenario) (*searchKit, error) {
	cfg.Tools = nil
	expandCfg, judgeCfg := cfg, cfg
	expandCfg.Instructions, judgeCfg.Instructions = stepInstructions, judgeInstructions
	expandCfg.MaxSteps, judgeCfg.MaxSteps = 1, 1
	finishCfg := expandCfg
	finishCfg.Instructions = cotInstructions
	k := &searchKit{problem: s.Turns[0], seeded: agent.CapabilitiesOf(cfg.Provider).Seed}
	var err error
	if k.finisher, err = agent.NewRunner(finishCfg); err != nil {
		return nil, err
	}
	if k.expander, err = agent.NewRunner(expandCfg); err != nil {
		return nil, err
	}
	if k.judge, err = agent.NewRunner(judgeCfg); err != nil {
		return nil, err
	}
	return k, nil
}

func (k *searchKit) call(ctx context.Context, r *agent.Runner, prompt string, seed int, maxTokens int) (string, error) {
	gen := agent.GenerationParams{MaxTokens: maxTokens}
	if k.seeded {
		gen.Seed = &seed
	}
	res, err := r.RunTurn(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: prompt}}, Generation: gen})
	if res != nil {
		k.mu.Lock()
		k.spent = k.spent.Add(res.Usage)
		k.last = res
		k.mu.Unlock()
	}
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// expand proposes branch next lines from the partial solution n.
func (k *searchKit) expand(ctx context.Context, n think.SearchNode[string], seed int) ([]string, error) {
	var out []string
	for i := range branch {
		text, err := k.call(ctx, k.expander, stepsPrompt(k.problem, n.State), seed*branch+i, 200)
		if err != nil {
			return out, err
		}
		if line := firstLine(text); line != "" {
			out = append(out, n.State+line+"\n")
		}
	}
	return out, nil
}

// finish completes a partial solution in one call.
func (k *searchKit) finish(ctx context.Context, steps string, seed int) (string, error) {
	if steps == "" {
		steps = "(none yet)\n"
	}
	return k.call(ctx, k.finisher, k.problem+"\n\nSteps so far:\n"+steps+"\nFinish the solution.", seed, 1024)
}

// result is the case's result for the solution text, with every call's
// usage. err, when set, is a failed last call.
func (k *searchKit) result(s eval.Scenario, text string, why string, err error) []eval.Result {
	result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: k.problem}}
	if k.last == nil {
		result.Err = fmt.Errorf("wordprob: the search made no model call: %s", why)
		return []eval.Result{result}
	}
	result.Err = err
	t := *k.last
	t.Text = strings.TrimSpace(text)
	t.Usage, t.UsageByModel = k.spent, map[string]agent.Usage{"": k.spent}
	result.Turn = &t
	return []eval.Result{result}
}

// searchStep runs each problem through think.Search. The model proposes
// the next line of working (expand). Code checks any arithmetic in the line
// with evaluate and throws out a line that gets it wrong. The model then
// judges whether the line is right, and a partial solution scores the share
// of its lines judged right (verify). The policy picks what to extend, a
// line merges with another that computed the same numbers in the same
// order, and an "Answer:" line ends a branch.
//
// The answer is the goal's. With no goal, the best partial solution is
// finished with the chain-of-thought prompt in one more call.
func searchStep(policy think.SearchPolicy) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		k, err := newSearchKit(cfg, s)
		if err != nil {
			return nil, err
		}
		search := think.Search[string]{
			Policy:   policy,
			Width:    width,
			MaxDepth: maxLines,
			MaxNodes: maxNodes,
			SeedBase: eval.RunOf(ctx) * 1000,
			Key:      workingKey,
			Expand:   k.expand,
			Verify: func(ctx context.Context, parent think.SearchNode[string], child string) (think.Verdict, error) {
				line := lastLine(child)
				if !arithmeticHolds(line) {
					return think.Verdict{Prune: true}, nil
				}
				reply, err := k.call(ctx, k.judge, judgePrompt(k.problem, child), stateSeed(child), 4)
				if err != nil {
					return think.Verdict{}, err
				}
				right := 0.0
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(reply)), "yes") {
					right = 1
				}
				score := (parent.Score*float64(parent.Depth) + right) / float64(parent.Depth+1)
				_, done := finalAnswer(line)
				return think.Verdict{Score: score, Done: done}, nil
			},
		}
		res, err := search.Run(ctx, "")
		if err != nil {
			return nil, err
		}
		if res.Goal != nil {
			return k.result(s, res.Goal.State, res.FirstErr, nil), nil
		}
		// No branch reached a checked answer within the budget, so the
		// best partial solution is finished in one call.
		more, err := k.finish(ctx, res.Best.State, stateSeed(res.Best.State))
		return k.result(s, res.Best.State+more, res.FirstErr, err), nil
	}
}

// mctsRollouts is how many rollouts MCTS plays per problem. Each round
// also expands a node with branch calls, so 8 rounds spend about what beam
// search does.
const mctsRollouts = 8

// mctsStep runs each problem through think.Search with SearchMCTS. Expand
// is beam search's, and verify checks only the arithmetic, so no judge
// call is made. A rollout finishes the partial solution with the
// chain-of-thought prompt, and an answer line is its own rollout. A
// rollout's value is 1 when all its arithmetic holds and its answer leads
// the rollouts' tally so far, ½ when only the arithmetic holds, and 0
// otherwise. So branches whose rollouts agree get visited more, as a vote
// would favor them. The answer leads the tally of rollouts weighted by
// value.
func mctsStep() eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		k, err := newSearchKit(cfg, s)
		if err != nil {
			return nil, err
		}
		var tally answerTally
		search := think.Search[string]{
			Policy:      think.SearchMCTS,
			MaxDepth:    maxLines,
			MaxRollouts: mctsRollouts,
			SeedBase:    eval.RunOf(ctx) * 1000,
			Key:         workingKey,
			Expand:      k.expand,
			Verify: func(_ context.Context, _ think.SearchNode[string], child string) (think.Verdict, error) {
				line := lastLine(child)
				_, done := finalAnswer(line)
				return think.Verdict{Prune: !arithmeticHolds(line), Done: done}, nil
			},
			Rollout: func(ctx context.Context, n think.SearchNode[string], seed int) (string, float64, error) {
				text := n.State
				if !n.Done {
					more, err := k.finish(ctx, n.State, seed)
					if err != nil {
						return "", 0, err
					}
					text += more
				}
				return text, tally.value(text), nil
			},
		}
		res, err := search.Run(ctx, "")
		if err != nil {
			return nil, err
		}
		text, ok := pickRollout(res.Rollouts)
		if !ok {
			return k.result(s, "", res.FirstErr, fmt.Errorf("wordprob: no rollout finished: %s", res.FirstErr)), nil
		}
		return k.result(s, text, res.FirstErr, nil), nil
	}
}

// answerTally counts the rollouts' answers in the order first reached.
type answerTally struct {
	order  []float64
	counts map[float64]int
}

// value adds text's answer to the tally and scores text: 1 when every
// equation in it holds and its answer leads the tally, ½ when only the
// equations hold, 0 when they don't or it has no answer. The earlier
// answer leads a tie.
func (t *answerTally) value(text string) float64 {
	ans, ok := answerOf(text)
	if !ok {
		return 0
	}
	if t.counts == nil {
		t.counts = map[float64]int{}
	}
	if t.counts[ans] == 0 {
		t.order = append(t.order, ans)
	}
	t.counts[ans]++
	if !textHolds(text) {
		return 0
	}
	lead := t.order[0]
	for _, a := range t.order {
		if t.counts[a] > t.counts[lead] {
			lead = a
		}
	}
	if ans == lead {
		return 1
	}
	return 0.5
}

// pickRollout returns the text of the best rollout for the answer with the
// most rollout value, the earliest-reached answer on ties. With every
// value 0, each rollout counts 1. ok is false when no rollout has an
// answer.
func pickRollout(rs []think.SearchRollout[string]) (string, bool) {
	weight := func(r think.SearchRollout[string]) float64 { return r.Value }
	total := 0.0
	for _, r := range rs {
		total += r.Value
	}
	if total == 0 {
		weight = func(think.SearchRollout[string]) float64 { return 1 }
	}
	var order []float64
	sum := map[float64]float64{}
	best := map[float64]int{}
	for i, r := range rs {
		ans, ok := answerOf(r.State)
		if !ok {
			continue
		}
		if _, seen := sum[ans]; !seen {
			order = append(order, ans)
			best[ans] = i
		}
		sum[ans] += weight(r)
		if r.Value > rs[best[ans]].Value {
			best[ans] = i
		}
	}
	if len(order) == 0 {
		return "", false
	}
	lead := order[0]
	for _, a := range order {
		if sum[a] > sum[lead] {
			lead = a
		}
	}
	return rs[best[lead]].State, true
}

func stepsPrompt(problem, steps string) string {
	if steps == "" {
		steps = "(none yet)\n"
	}
	return problem + "\n\nSteps so far:\n" + steps + "\nWrite the next step."
}

func judgePrompt(problem, steps string) string {
	return problem + "\n\nSteps:\n" + steps + "\nIs the last step correct?"
}

func firstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func lastLine(state string) string {
	ls := strings.Split(strings.TrimRight(state, "\n"), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

// finalAnswer reads an "Answer:" line's number.
func finalAnswer(line string) (float64, bool) {
	if !answerLine.MatchString(line) {
		return 0, false
	}
	return answerOf(line)
}

// stateSeed is a seed fixed by the state, so the same line in the same
// place gets the same judgement on every run.
func stateSeed(state string) int {
	h := fnv.New32a()
	h.Write([]byte(state))
	return int(h.Sum32() & 0x7fffffff)
}

// equation is "<arithmetic> = <number>". The left side holds only digits,
// spaces, parentheses, operators and decimal points, so prose before it is
// left out.
var equation = regexp.MustCompile(`([\d\s().,+\-*/×÷]*\d[\d\s().,+\-*/×÷]*)=\s*\$?\s*(-?[\d,]*\.?\d+)`)

// arithmeticHolds checks every equation in line with evaluate. An equation
// whose left side evaluate can't parse, or that has no operator, is left
// alone. One that evaluates to a different number fails the line. A right
// side rounded to its own decimal places counts as equal, so 10 / 3 = 3.33
// and 10 / 3 = 3.3 hold, and 10 / 3 = 3.4 doesn't.
func arithmeticHolds(line string) bool {
	for _, m := range equation.FindAllStringSubmatch(line, -1) {
		lhs := strings.Trim(m[1], " .,")
		if !strings.ContainsAny(strings.TrimLeft(lhs, "-"), "+-*/×÷") {
			continue
		}
		got, err := evaluate(lhs)
		if err != nil {
			continue
		}
		want, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", ""), 64)
		if err != nil {
			continue
		}
		places := 0
		if i := strings.IndexByte(m[2], '.'); i >= 0 {
			places = len(m[2]) - i - 1
		}
		if math.Abs(got-want) > 0.5*math.Pow(10, -float64(places))+1e-9 {
			return false
		}
	}
	return true
}

// textHolds checks the arithmetic on every line of text.
func textHolds(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if !arithmeticHolds(line) {
			return false
		}
	}
	return true
}

// workingKey is the numbers a partial solution has written, in order, so
// two that differ only in wording merge.
// A state with no numbers yet merges with nothing.
func workingKey(state string) (string, bool) {
	ns := number.FindAllString(state, -1)
	if len(ns) == 0 {
		return "", false
	}
	return strings.Join(ns, " "), true
}
