// Package wordprob is the thinking mission's first checked task (#385, #395):
// 50 grade-school word problems from GSM8K, each with one numeric answer that
// code checks exactly. Its ladder starts from the bare model and adds what
// chakra already has, one step at a time: chain of thought and a vote
// (#386), then a calculator tool under the vote (#387). `make calibrate`
// measures any step's pass@1 against its pass@k.
package wordprob

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// Instructions is the bare step's system prompt. It asks for the answer
// alone, so the next step's working shows what working adds.
const Instructions = "Solve the word problem. Reply with one line of the form \"Answer: <number>\", with the number alone: no units, no commas. Don't show any working."

// cotInstructions is the chain-of-thought step's prompt. #385 calibrated
// with it, as the bare step of the time.
const cotInstructions = "Solve the word problem. Work it out step by step if that helps, then end with a last line of the form \"Answer: <number>\", with the number alone: no units, no commas."

// calcRules is what the checked-steps step adds to the prompt.
const calcRules = "Work out every number with the calc tool, one expression per call, and use the results it returns. Don't do arithmetic in your head."

// draws is how many times the vote step runs each problem.
const draws = 5

//go:embed testdata/gsm8k.jsonl
var problemsJSONL []byte

// mathJSONL is 50 MATH competition problems at levels 3 to 5 with integer
// answers, the harder set #385's calibration asked for once GSM8K left the
// larger models no room.
//
//go:embed testdata/math.jsonl
var mathJSONL []byte

// problem is one case: the question, and the number that answers it.
type problem struct {
	ID       int    `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func problems() ([]problem, error) { return readProblems(problemsJSONL, "gsm8k.jsonl") }

func mathProblems() ([]problem, error) { return readProblems(mathJSONL, "math.jsonl") }

func readProblems(raw []byte, name string) ([]problem, error) {
	var out []problem
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		var p problem
		if err := json.Unmarshal(sc.Bytes(), &p); err != nil {
			return nil, fmt.Errorf("wordprob: testdata/%s: %w", name, err)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}

// Ladder is wordprob's steps over its 50 problems.
func Ladder() eval.Ladder {
	ps, err := problems()
	if err != nil {
		panic(err)
	}
	return ladderOver("wordprob", ps)
}

// MathLadder is the same steps over 50 MATH problems, levels 3 to 5. Run
// it with make exercise LADDER=math, or make calibrate LADDER=math.
func MathLadder() eval.Ladder {
	ps, err := mathProblems()
	if err != nil {
		panic(err)
	}
	return ladderOver("wordprob math", ps)
}

// DecomposeLadder compares chain of thought with least-to-most on the GSM8K
// problems (#390). It is its own ladder because a step's driver replaces
// the one before it, so a decompose step in the main ladder would end the
// vote. Run it with make exercise LADDER=decompose.
func DecomposeLadder() eval.Ladder {
	ps, err := problems()
	if err != nil {
		panic(err)
	}
	return decomposeOver("wordprob decompose", ps)
}

// MathDecomposeLadder is DecomposeLadder over the MATH problems. Run it with
// make exercise LADDER=math-decompose.
func MathDecomposeLadder() eval.Ladder {
	ps, err := mathProblems()
	if err != nil {
		panic(err)
	}
	return decomposeOver("wordprob math decompose", ps)
}

// maxParts is how many smaller questions decompose asks at most.
const maxParts = 5

func ladderOver(name string, ps []problem) eval.Ladder {
	return eval.Ladder{
		Name: name,
		Steps: []eval.Step{
			{Name: "bare"},
			{Name: "+ chain of thought", Configure: withCoT},
			{Name: "+ vote", Driver: vote(draws)},
			{Name: "+ checked vote", Driver: checkedVote(draws, 0)},
			{Name: "+ checked vote, half", Driver: checkedVote(draws, 0.5)},
			{Name: "+ checked steps", Configure: withCalc},
			{Name: "+ beam search", Driver: searchStep(agent.SearchBeam)},
			{Name: "+ best-first", Driver: searchStep(agent.SearchBestFirst)},
			{Name: "+ MCTS", Driver: mctsStep()},
		},
		Cases: casesOf(ps),
	}
}

func decomposeOver(name string, ps []problem) eval.Ladder {
	return eval.Ladder{
		Name: name,
		Steps: []eval.Step{
			{Name: "chain of thought", Configure: withCoT},
			{Name: "+ decompose", Driver: decompose(maxParts)},
		},
		Cases: casesOf(ps),
	}
}

func casesOf(ps []problem) []eval.SuiteCase {
	var cs []eval.SuiteCase
	for _, p := range ps {
		cs = append(cs, eval.Single(eval.Case{Name: p.Question, Input: p.Question}, answerScorer(p.Answer), eval.NoError()))
	}
	return cs
}

// withCoT asks for the working before the answer.
func withCoT(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
	cfg.Instructions = cotInstructions
	return cfg, nil
}

var (
	answerLine = regexp.MustCompile(`(?im)^\W*answer\W*[:=]\s*(.+)$`)
	number     = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)
)

// answerOf is the number an answer gives: the last number on its last
// "Answer:" line, or the last number in the text when it has no such line.
// It reports false when the text holds no number.
func answerOf(text string) (float64, bool) {
	if ms := answerLine.FindAllStringSubmatch(text, -1); len(ms) > 0 {
		text = ms[len(ms)-1][1]
	}
	ns := number.FindAllString(text, -1)
	if len(ns) == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(ns[len(ns)-1], ",", ""), 64)
	return f, err == nil
}

// answerScorer passes an answer whose number equals want.
func answerScorer(want string) eval.Scorer {
	w, _ := strconv.ParseFloat(want, 64)
	return scorer(func(r eval.Result) eval.Score {
		s := eval.Score{Name: "Answer", Want: want}
		if r.Turn == nil {
			s.Detail = "no answer"
			return s
		}
		got, ok := answerOf(r.Turn.Text)
		switch {
		case !ok:
			s.Detail = "no number in the answer"
		case math.Abs(got-w) > 1e-6:
			s.Detail = "answered " + strconv.FormatFloat(got, 'f', -1, 64)
		default:
			s.Pass, s.Value = true, 1
		}
		return s
	})
}

type scorer func(eval.Result) eval.Score

func (f scorer) Score(r eval.Result) eval.Score { return f(r) }

// withCalc offers the calc tool, and asks the model to compute with it.
// Each number the tool returns is a step that code checked (#387).
func withCalc(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "calc", "Evaluate one arithmetic expression, such as \"(16 - 3 - 4) * 2\" or \"1250.5 / 3\". It takes numbers, + - * /, and parentheses.",
		func(_ context.Context, in struct {
			Expr string `json:"expr" jsonschema_description:"the expression, such as (16 - 3 - 4) * 2"`
		}) (string, error) {
			v, err := evaluate(in.Expr)
			if err != nil {
				return "", fmt.Errorf("calc: %w", err)
			}
			return strconv.FormatFloat(v, 'f', -1, 64), nil
		}, agent.ReadOnly())
	if err != nil {
		return cfg, err
	}
	cfg.Tools = src
	cfg.Instructions += "\n" + calcRules
	return cfg, nil
}

// vote runs each problem n times through agent.Consensus, and answers with
// the number most draws give. Draws are seeded when the provider takes a
// seed, and sample at the connection's temperature, as #385's calibration
// did. The case's usage is every draw's. The events and the answer are the
// winning draw's, or the first finished draw's on a vote with no winner.
func vote(n int) eval.Driver { return voteWith(n, nil) }

// checkedVote draws as vote does, with the same seeds, and counts the
// draws differently (#453). Code checks every equation in each draft. A
// draft whose arithmetic holds counts as one vote for its answer, and one
// whose arithmetic fails counts failWeight. When no draft counts for
// anything, the plain vote decides.
func checkedVote(n int, failWeight float64) eval.Driver {
	return voteWith(n, func(ds []agent.DrawResult) int { return checkedPick(ds, failWeight) })
}

// checkedPick returns the index of the draw to answer with, or -1 to leave
// it to the plain vote. The answer with the most weight wins, and the
// earliest answer wins a tie. Within it, the earliest draft whose
// arithmetic holds is picked, or else the earliest draft.
func checkedPick(ds []agent.DrawResult, failWeight float64) int {
	var order []float64
	weight := map[float64]float64{}
	pick := map[float64]int{}
	held := map[float64]bool{}
	total := 0.0
	for i, d := range ds {
		if d.Result == nil {
			continue
		}
		ans, ok := answerOf(d.Result.Text)
		if !ok {
			continue
		}
		holds := textHolds(d.Result.Text)
		if _, seen := pick[ans]; !seen {
			order = append(order, ans)
			pick[ans] = i
		}
		if holds && !held[ans] {
			pick[ans], held[ans] = i, true
		}
		w := failWeight
		if holds {
			w = 1
		}
		weight[ans] += w
		total += w
	}
	if total == 0 {
		return -1
	}
	lead := order[0]
	for _, a := range order {
		if weight[a] > weight[lead] {
			lead = a
		}
	}
	return pick[lead]
}

// voteWith is vote, with pick choosing the answering draw when it returns
// an index. Nil, or -1, keeps the plain vote's choice.
func voteWith(n int, pick func([]agent.DrawResult) int) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		runner, err := agent.NewRunner(cfg)
		if err != nil {
			return nil, err
		}
		events := map[int][]agent.Event{}
		c := agent.Consensus{
			Runner: runner,
			Draws:  n,
			// Each repeat draws its own n seeds, so REPEATS shows how the
			// vote varies (#20).
			SeedBase: eval.RunOf(ctx) * n,
			Key: func(res *agent.TurnResult) (string, bool) {
				v, ok := answerOf(res.Text)
				return strconv.FormatFloat(v, 'f', -1, 64), ok
			},
			Emit: func(e agent.DrawEvent) { events[e.Draw] = append(events[e.Draw], e.Event) },
		}
		res, err := c.Run(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: s.Turns[0]}}})
		if err != nil {
			return nil, err
		}
		var spent agent.Usage
		chosen := -1
		for i, d := range res.Draws {
			if d.Result == nil {
				continue
			}
			spent = spent.Add(d.Result.Usage)
			if d.Result == res.Winner || (res.Winner == nil && chosen < 0) {
				chosen = i
			}
		}
		if pick != nil {
			if i := pick(res.Draws); i >= 0 {
				chosen = i
			}
		}
		result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: s.Turns[0]}}
		if chosen < 0 {
			result.Err = fmt.Errorf("wordprob: no draw finished")
			for _, d := range res.Draws {
				if d.Err != "" {
					result.Err = fmt.Errorf("wordprob: no draw finished: %s", d.Err)
					break
				}
			}
			return []eval.Result{result}, nil
		}
		t := *res.Draws[chosen].Result
		t.Usage, t.UsageByModel = spent, map[string]agent.Usage{"": spent}
		result.Turn, result.Events = &t, events[chosen]
		return []eval.Result{result}, nil
	}
}
