package wordprob

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// planRules is the prompt for decompose's first call, which lists the
// smaller questions and answers none of them.
const planRules = "Don't solve the problem yet. List the smaller questions you'd answer first to solve it, simplest first, as a numbered list with one question per line. Leave out the problem's own question, and answer nothing."

// finalPart is decompose's last turn, which asks the problem itself once
// every smaller question has its answer.
const finalPart = "Now solve the problem itself, using the answers above."

// partLine is one item of a numbered list, such as "1. ..." or "2) ...".
var partLine = regexp.MustCompile(`(?m)^\s*\d+[.)]\s+(.+?)\s*$`)

// parts is the questions a numbered list in text holds, n at most.
func parts(text string, n int) []string {
	var out []string
	for _, m := range partLine.FindAllStringSubmatch(text, -1) {
		if len(out) == n {
			break
		}
		out = append(out, m[1])
	}
	return out
}

// decompose solves each problem least to most (#390). One call lists up to
// n smaller questions. Then one conversation asks them in order, each turn
// with the earlier answers in view, and ends by asking the problem itself.
// The solving turns keep the step's instructions, so the step differs from
// chain of thought only in the breakdown. With no list to read, it asks
// the problem in one turn, as chain of thought does. The case's answer is
// the last turn's, and its usage is every call's, the plan's included.
func decompose(n int) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		problem := s.Turns[0]
		plan := cfg
		plan.Instructions = strings.TrimSpace(cfg.Instructions + "\n\n" + planRules)
		planned, err := eval.RunScenario(ctx, plan, eval.Scenario{Name: s.Name + "#plan", Turns: []string{problem}})
		if err != nil {
			return nil, err
		}
		out := planned
		last := eval.Final(planned)
		if last.Err != nil || last.Turn == nil {
			return out, nil
		}
		ps := parts(last.Turn.Text, n)
		turns := []string{problem}
		if len(ps) > 0 {
			turns = []string{fmt.Sprintf("%s\n\nFirst, %s", problem, ps[0])}
			turns = append(turns, ps[1:]...)
			turns = append(turns, finalPart)
		}
		solved, err := eval.RunScenario(ctx, cfg, eval.Scenario{Name: s.Name, Turns: turns})
		return append(out, solved...), err
	}
}
