package wordprob

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/think"
)

// steerInstructions asks the lead model to manage the worker rather than
// solve the problem. The tools refuse a line the worker didn't write, and
// the driver drops an answer no finish call returned.
const steerInstructions = `You manage a small worker model that solves a math problem one line at a time. You don't solve it yourself. Your answer counts only when a finish call returned it, and every line you pass to a tool has to be one the worker proposed.

- propose(steps) asks the worker for three next lines after the steps so far (one line each, "" for none yet). Code marks each line whose arithmetic is wrong.
- finish(steps) asks the worker to complete the steps so far and give an answer.

Grow the solution from the lines that look right, finish one or more partial solutions, and compare the answers. End with one line of the form "Answer: <number>", using an answer a finish call returned.`

// steerSteps caps the lead's turn: a few proposes and finishes.
const steerSteps = 12

// SteerLadder asks whether a cheap lead model running the search parts as
// tools lifts a weak worker (#389). It runs on the MATH problems. The
// worker is the run's escalation model, such as make exercise LADDER=steer
// LIVE=haiku FRONTIER=qwen3-1.7b. The steps are arms rather than a climb:
// the worker alone with chain of thought and with MCTS, the lead steering
// the worker, and the lead alone at the connection's effort and at high.
// A step's driver carries to the steps after it, so the lead arms set
// RunScenario. A scripted run uses the stand-in as both.
func SteerLadder(ctx context.Context) (eval.Ladder, func(), error) {
	ps, err := mathProblems()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	w := common.Model{Provider: Scripted(), Name: "scripted worker"}
	if es := common.EscalationsOf(ctx); len(es) > 0 {
		w = es[0]
	}
	return eval.Ladder{
		Name: "wordprob steer",
		Steps: []eval.Step{
			{Name: "worker, chain of thought", Driver: onWorker(w, cotStep())},
			{Name: "worker, MCTS", Driver: onWorker(w, mctsStep())},
			{Name: "lead steers worker", Driver: steerStep(w)},
			{Name: "lead, chain of thought", Configure: withCoT, Driver: eval.RunScenario},
			{Name: "lead, high effort", Configure: withEffort("high"), Driver: eval.RunScenario},
		},
		Cases: casesOf(ps),
	}, func() {}, nil
}

// cotStep answers with the chain-of-thought prompt in one call, as a
// driver, so onWorker can hand it to the worker.
func cotStep() eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		k, err := newSearchKit(cfg, s)
		if err != nil {
			return nil, err
		}
		text, err := k.call(ctx, k.finisher, k.problem, eval.RunOf(ctx), 4096)
		why := ""
		if err != nil {
			why = err.Error()
		}
		return k.result(s, text, why, err), nil
	}
}

// onWorker runs d on the worker's provider, and counts the usage under the
// worker's name, so the lead's prices don't apply to it.
func onWorker(w common.Model, d eval.Driver) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		cfg.Provider = w.Provider
		rs, err := d(ctx, cfg, s)
		for i := range rs {
			if t := rs[i].Turn; t != nil {
				t.UsageByModel = map[string]agent.Usage{w.Name: t.Usage}
			}
		}
		return rs, err
	}
}

// withEffort is chain of thought at effort e, set on every model call.
func withEffort(e string) func(agent.RunnerConfig) (agent.RunnerConfig, error) {
	return func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
		cfg.Instructions = cotInstructions
		cfg.StepStages = append(cfg.StepStages[:len(cfg.StepStages):len(cfg.StepStages)], agent.StepStage{
			Name:  "wordprob.effort",
			Scope: agent.ScopeRequest,
			Run: func(_ context.Context, _ agent.StepInfo, v agent.StepView) (agent.StepView, error) {
				v.Generation.Effort = e
				return v, nil
			},
		})
		return cfg, nil
	}
}

// steerStep gives the lead model propose and finish tools that call the
// worker, and runs the lead's turn. The worker's lines and answers are
// recorded, so a tool refuses steps the worker didn't write, and an answer
// no finish returned doesn't count.
func steerStep(w common.Model) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		wcfg := cfg
		wcfg.Provider = w.Provider
		k, err := newSearchKit(wcfg, s)
		if err != nil {
			return nil, err
		}
		st := &steering{k: k, seed: eval.RunOf(ctx) * 1000, lines: map[string]bool{}, answers: map[float64]bool{}}
		src, err := st.tools()
		if err != nil {
			return nil, err
		}
		lead := cfg
		lead.Tools = src
		lead.Instructions = steerInstructions
		lead.MaxSteps = steerSteps
		r, err := agent.NewRunner(lead)
		if err != nil {
			return nil, err
		}
		res, err := r.RunTurn(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: k.problem}}})
		result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: k.problem}, Err: err}
		if res == nil {
			return []eval.Result{result}, nil
		}
		t := *res
		k.mu.Lock()
		worker := k.spent
		k.mu.Unlock()
		t.UsageByModel = map[string]agent.Usage{"": res.Usage, w.Name: worker}
		t.Usage = res.Usage.Add(worker)
		if ans, ok := answerOf(t.Text); ok && !st.returned(ans) {
			t.Text = "The lead gave an answer that no finish call returned."
		}
		result.Turn = &t
		return []eval.Result{result}, nil
	}
}

// steering is one case's tools: the worker's search kit, and every line
// and answer the worker has given.
type steering struct {
	k *searchKit

	mu      sync.Mutex
	seed    int
	lines   map[string]bool
	answers map[float64]bool
}

type stepsArg struct {
	Steps string `json:"steps" jsonschema_description:"the steps so far, one line each, every one proposed by the worker; empty for none yet"`
}

func (st *steering) tools() (*agent.FuncSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "propose", "Ask the worker for three next lines after the steps so far. Each comes back marked when its arithmetic is wrong.",
		func(ctx context.Context, in stepsArg) (string, error) {
			steps, err := st.check(in.Steps)
			if err != nil {
				return "", err
			}
			got, err := st.k.expand(ctx, think.SearchNode[string]{State: steps}, st.nextSeed())
			if err != nil {
				return "", err
			}
			var b strings.Builder
			for i, next := range got {
				line := lastLine(next)
				st.mu.Lock()
				st.lines[line] = true
				st.mu.Unlock()
				mark := ""
				if !arithmeticHolds(line) {
					mark = "  [arithmetic wrong]"
				}
				fmt.Fprintf(&b, "%d. %s%s\n", i+1, line, mark)
			}
			if b.Len() == 0 {
				return "The worker proposed no line.", nil
			}
			return b.String(), nil
		}, agent.ReadOnly())
	if err != nil {
		return nil, err
	}
	err = agent.AddFunc(src, "finish", "Ask the worker to complete the steps so far and give an answer.",
		func(ctx context.Context, in stepsArg) (string, error) {
			steps, err := st.check(in.Steps)
			if err != nil {
				return "", err
			}
			more, err := st.k.finish(ctx, steps, st.nextSeed())
			if err != nil {
				return "", err
			}
			ans, ok := answerOf(more)
			if !ok {
				return "The worker's completion has no answer:\n" + more, nil
			}
			st.mu.Lock()
			st.answers[ans] = true
			st.mu.Unlock()
			holds := "holds"
			if !textHolds(steps + more) {
				holds = "is wrong somewhere"
			}
			return fmt.Sprintf("%s\n\nAnswer: %s. Its arithmetic %s.", strings.TrimSpace(more), strconv.FormatFloat(ans, 'f', -1, 64), holds), nil
		}, agent.ReadOnly())
	return src, err
}

// check returns steps with one line per line and a trailing newline, or an
// error naming a line the worker didn't propose.
func (st *steering) check(steps string) (string, error) {
	var out strings.Builder
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, line := range strings.Split(steps, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(listMark.ReplaceAllString(strings.TrimSpace(line), ""), "[arithmetic wrong]"))
		if line == "" {
			continue
		}
		if !st.lines[line] {
			return "", fmt.Errorf("the worker didn't propose %q. Pass only lines propose returned", line)
		}
		out.WriteString(line + "\n")
	}
	return out.String(), nil
}

// listMark is a list number or bullet the lead may copy from propose's
// reply.
var listMark = regexp.MustCompile(`^(\d+\.|-)\s+`)

func (st *steering) nextSeed() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.seed++
	return st.seed
}

func (st *steering) returned(ans float64) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.answers[ans]
}
