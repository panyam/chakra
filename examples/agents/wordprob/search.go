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

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// stepInstructions asks for one line of working at a time, so the search
// can check and rank each line before it builds on it.
const stepInstructions = "Solve the word problem one step at a time. Reply with only the next step, as one line, writing any arithmetic as an equation such as \"16 - 3 - 4 = 9\". When the steps so far give the answer, reply with one line of the form \"Answer: <number>\" instead, with the number alone: no units, no commas."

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

// searchStep runs each problem through agent.Search. The model proposes
// the next line of working (expand). Code checks any arithmetic in the line
// with evaluate and throws out a line that gets it wrong. The model then
// judges whether the line is right, and a partial solution scores the share
// of its lines judged right (verify). The policy picks what to extend, a
// line merges with another that computed the same numbers in the same
// order, and an "Answer:" line ends a branch.
//
// The case's usage is every call's, so tokens per correct answer counts
// the whole search. The answer is the goal's. With no goal, the best
// partial solution is finished with the chain-of-thought prompt in one more
// call.
func searchStep(policy agent.SearchPolicy) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		cfg.Tools = nil
		expandCfg, judgeCfg := cfg, cfg
		expandCfg.Instructions, judgeCfg.Instructions = stepInstructions, judgeInstructions
		expandCfg.MaxSteps, judgeCfg.MaxSteps = 1, 1
		finishCfg := expandCfg
		finishCfg.Instructions = cotInstructions
		finisher, err := agent.NewRunner(finishCfg)
		if err != nil {
			return nil, err
		}
		expander, err := agent.NewRunner(expandCfg)
		if err != nil {
			return nil, err
		}
		judge, err := agent.NewRunner(judgeCfg)
		if err != nil {
			return nil, err
		}
		seeded := agent.CapabilitiesOf(cfg.Provider).Seed
		problem := s.Turns[0]
		var (
			mu    sync.Mutex
			spent agent.Usage
			last  *agent.TurnResult
		)
		call := func(ctx context.Context, r *agent.Runner, prompt string, seed int, maxTokens int) (string, error) {
			gen := agent.GenerationParams{MaxTokens: maxTokens}
			if seeded {
				gen.Seed = &seed
			}
			res, err := r.RunTurn(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: prompt}}, Generation: gen})
			if res != nil {
				mu.Lock()
				spent = spent.Add(res.Usage)
				last = res
				mu.Unlock()
			}
			if err != nil {
				return "", err
			}
			return res.Text, nil
		}
		search := agent.Search[string]{
			Policy:   policy,
			Width:    width,
			MaxDepth: maxLines,
			MaxNodes: maxNodes,
			SeedBase: eval.RunOf(ctx) * 1000,
			Key:      workingKey,
			Expand: func(ctx context.Context, n agent.SearchNode[string], seed int) ([]string, error) {
				var out []string
				for i := range branch {
					text, err := call(ctx, expander, stepsPrompt(problem, n.State), seed*branch+i, 200)
					if err != nil {
						return out, err
					}
					if line := firstLine(text); line != "" {
						out = append(out, n.State+line+"\n")
					}
				}
				return out, nil
			},
			Verify: func(ctx context.Context, parent agent.SearchNode[string], child string) (agent.Verdict, error) {
				line := lastLine(child)
				if !arithmeticHolds(line) {
					return agent.Verdict{Prune: true}, nil
				}
				reply, err := call(ctx, judge, judgePrompt(problem, child), stateSeed(child), 4)
				if err != nil {
					return agent.Verdict{}, err
				}
				right := 0.0
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(reply)), "yes") {
					right = 1
				}
				score := (parent.Score*float64(parent.Depth) + right) / float64(parent.Depth+1)
				_, done := finalAnswer(line)
				return agent.Verdict{Score: score, Done: done}, nil
			},
		}
		res, err := search.Run(ctx, "")
		if err != nil {
			return nil, err
		}
		result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: problem}}
		pick := res.Goal
		if pick == nil {
			pick = res.Best
		}
		if last == nil {
			result.Err = fmt.Errorf("wordprob: the search made no model call: %s", res.FirstErr)
			return []eval.Result{result}, nil
		}
		text := pick.State
		if res.Goal == nil {
			// No branch reached a checked answer within the budget, so the
			// best partial solution is finished in one call.
			more, err := call(ctx, finisher, problem+"\n\nSteps so far:\n"+pick.State+"\nFinish the solution.", stateSeed(pick.State), 1024)
			if err != nil {
				result.Err = err
			}
			text += more
		}
		t := *last
		t.Text = strings.TrimSpace(text)
		t.Usage, t.UsageByModel = spent, map[string]agent.Usage{"": spent}
		result.Turn = &t
		return []eval.Result{result}, nil
	}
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
