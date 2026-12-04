package wordprob

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/think"
)

// cascadeDraws is the worker's vote size, and cascadeAgree how many of its
// draws must agree for the vote gate to keep the worker's answer.
const (
	cascadeDraws = 5
	cascadeAgree = 4
)

// cascadeFloors are the reply gates' thresholds on the worker's mean
// logprob over its whole reply. On 1.7B's MATH replies, -0.08 escalates
// about 45% of them and -0.15 about 24% (README, "Escalating the unsure
// answers").
var cascadeFloors = []float64{-0.08, -0.15}

// answerFloor is the answer gate's threshold on the least likely token
// after "Answer:". 1.7B is about as sure of a wrong number as a right one,
// so this gate is the contrast.
const answerFloor = -0.1

// lengthCap is the length gate's threshold on the worker's output tokens.
// A long reply is often a lost one. Replayed over the first live run's
// journal, 800 escalates about as many problems as the -0.08 reply gate
// (README, "Escalating the unsure answers").
const lengthCap = 800

// checkInstructions asks the lead to check the worker's solution rather
// than solve the problem.
const checkInstructions = `You check another model's solution to a math problem. Read the problem and the solution, and check its reasoning and its arithmetic. Keep your check short. End with a last line of the form "Verdict: yes" when the final answer is right, or "Verdict: no" when it is wrong.`

// CascadeLadder asks whether escalating only the problems the worker seems
// unsure of keeps most of the lead's score at a fraction of its cost (#21).
// It runs on the MATH problems. The worker is the run's escalation model,
// as in the steer ladder, such as make exercise LADDER=cascade LIVE=haiku
// FRONTIER=qwen3-1.7b. The steps are arms. Two gates read how sure the
// worker is: a vote that splits, and logprobs (#18), over the whole reply
// and over the answer alone. Two more need no logprobs: the reply's length,
// and the lead judging the worker's solution.
// Every step sets its own driver, since a driver carries to the steps
// after it.
func CascadeLadder(ctx context.Context) (eval.Ladder, func(), error) {
	ps, err := mathProblems()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	w := common.Model{Provider: Scripted(), Name: "scripted worker"}
	if es := common.EscalationsOf(ctx); len(es) > 0 {
		w = es[0]
	}
	steps := []eval.Step{
		{Name: "worker, chain of thought", Configure: withCoT, Driver: cascadeStep(w, nil, false)},
		{Name: "escalate a split vote", Driver: cascadeStep(w, nil, true)},
		{Name: "escalate when answer min logprob < " + num(answerFloor), Driver: cascadeStep(w, answerAbove(answerFloor), false)},
	}
	for _, floor := range cascadeFloors {
		steps = append(steps, eval.Step{
			Name:   "escalate when reply mean logprob < " + num(floor),
			Driver: cascadeStep(w, replyAbove(floor), false),
		})
	}
	steps = append(steps,
		eval.Step{Name: "escalate when the reply runs over " + strconv.Itoa(lengthCap) + " tokens", Driver: cascadeStep(w, replyUnder(lengthCap), false)},
		eval.Step{Name: "escalate when the lead judges it wrong", Driver: cascadeStep(w, judged, false)},
		eval.Step{Name: "lead, chain of thought", Driver: eval.RunScenario},
	)
	return eval.Ladder{Name: "wordprob cascade", Steps: steps, Cases: casesOf(ps)}, func() {}, nil
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// cascadeStep runs each problem through think.Cascade, with the worker
// first and the run's own model as the lead. gate checks the worker's one
// answer. vote gates on a vote of cascadeDraws instead. With neither, the
// worker answers alone, and the lead never runs.
//
// The usage of each tier goes under its own name, so the lead's prices
// don't apply to the worker.
func cascadeStep(w common.Model, gate gate, vote bool) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		cfg.Tools = nil
		wcfg := cfg
		wcfg.Provider = w.Provider
		wcfg.Generation.MaxTokens = 4096
		wcfg.Generation.Logprobs = &agent.LogprobsRequest{}
		worker, err := agent.NewRunner(wcfg)
		if err != nil {
			return nil, err
		}
		seeded := agent.CapabilitiesOf(w.Provider).Seed
		first := think.CascadeTier{Name: w.Name, Run: func(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
			if seeded {
				seed := eval.RunOf(ctx)
				req.Generation.Seed = &seed
			}
			return worker.RunTurn(ctx, req)
		}}
		switch {
		case vote:
			first = voteTier(w.Name, worker)
		case gate != nil:
			first.Accept = gate(cfg)
		}
		tiers := []think.CascadeTier{first}
		if vote || gate != nil {
			lead, err := agent.NewRunner(cfg)
			if err != nil {
				return nil, err
			}
			tiers = append(tiers, think.CascadeTier{Name: "", Run: lead.RunTurn})
		}
		c := think.Cascade{Tiers: tiers}
		res, err := c.Run(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: s.Turns[0]}}})
		result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: s.Turns[0]}, Err: err}
		if res == nil || res.Result == nil {
			if err == nil {
				result.Err = fmt.Errorf("wordprob: the cascade gave no answer")
			}
			return []eval.Result{result}, nil
		}
		t := *res.Result
		t.Usage, t.UsageByModel = res.Usage, res.UsageByTier
		result.Turn = &t
		return []eval.Result{result}, nil
	}
}

// A gate builds a tier's Accept. It gets the lead's config, which a gate
// that asks the lead needs.
type gate func(lead agent.RunnerConfig) func(context.Context, agent.TurnRequest, *agent.TurnResult) (think.CascadeVerdict, error)

// on builds a gate from a check that reads the worker's answer alone.
func on(check func(*agent.TurnResult) (bool, float64)) gate {
	return func(agent.RunnerConfig) func(context.Context, agent.TurnRequest, *agent.TurnResult) (think.CascadeVerdict, error) {
		return func(_ context.Context, _ agent.TurnRequest, res *agent.TurnResult) (think.CascadeVerdict, error) {
			ok, score := check(res)
			return think.CascadeVerdict{OK: ok, Score: score}, nil
		}
	}
}

// replyAbove keeps an answer when the reply's mean logprob is at least
// floor. A reply with no logprobs escalates, since nothing says the worker
// is sure of it. The score is the mean.
func replyAbove(floor float64) gate {
	return on(func(res *agent.TurnResult) (bool, float64) {
		st := agent.StatsOf(res.Logprobs)
		if st.Tokens == 0 {
			return false, 0
		}
		return st.Mean >= floor, st.Mean
	})
}

// answerAbove keeps an answer when every token after its last "Answer:"
// has a logprob of at least floor. An answer with no logprobs, or no
// answer line, escalates. The score is the least likely token's logprob.
func answerAbove(floor float64) gate {
	return on(func(res *agent.TurnResult) (bool, float64) {
		span, ok := agent.LogprobsAfter(res.Logprobs, "Answer:")
		st := agent.StatsOf(span)
		if !ok || st.Tokens == 0 {
			return false, 0
		}
		return st.Min >= floor, st.Min
	})
}

// replyUnder keeps an answer when the worker wrote at most limit output
// tokens. It needs no logprobs. A provider that reports no usage counts as
// zero, so every answer is kept. The score is the token count.
func replyUnder(limit int) gate {
	return on(func(res *agent.TurnResult) (bool, float64) {
		n := res.Usage.OutputTokens
		return n <= limit, float64(n)
	})
}

// judged asks the lead whether the worker's solution is right, and keeps
// the answer on "Verdict: yes". Any other reply escalates. The judge's
// tokens go under "", the run's own model, so they are priced as the
// lead's. The score is 1 for yes.
func judged(lead agent.RunnerConfig) func(context.Context, agent.TurnRequest, *agent.TurnResult) (think.CascadeVerdict, error) {
	lead.Instructions = checkInstructions
	lead.Tools = nil
	return func(ctx context.Context, req agent.TurnRequest, res *agent.TurnResult) (think.CascadeVerdict, error) {
		judge, err := agent.NewRunner(lead)
		if err != nil {
			return think.CascadeVerdict{}, err
		}
		ask := "Problem:\n" + req.History[len(req.History)-1].Text + "\n\nSolution:\n" + res.Text
		out, err := judge.RunTurn(ctx, agent.TurnRequest{History: []agent.Message{{Role: agent.RoleUser, Text: ask}}})
		if err != nil {
			return think.CascadeVerdict{}, err
		}
		v := think.CascadeVerdict{Usage: out.Usage, By: ""}
		if m := verdictLine.FindAllStringSubmatch(out.Text, -1); len(m) > 0 && strings.EqualFold(m[len(m)-1][1], "yes") {
			v.OK, v.Score = true, 1
		}
		return v, nil
	}
}

// verdictLine finds a judge's "Verdict: yes" or "Verdict: no".
var verdictLine = regexp.MustCompile(`(?i)verdict\W*[:=]\s*\**\s*(yes|no)\b`)

// voteTier runs the worker cascadeDraws times through think.Consensus and
// answers with the winner. Its Accept keeps the winner when at least
// cascadeAgree draws gave it. The score is how many did. The result's
// usage is every draw's.
func voteTier(name string, worker *agent.Runner) think.CascadeTier {
	agree := 0
	return think.CascadeTier{
		Name: name,
		Run: func(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error) {
			c := think.Consensus{
				Runner:   worker,
				Draws:    cascadeDraws,
				SeedBase: eval.RunOf(ctx) * cascadeDraws,
				Key: func(res *agent.TurnResult) (string, bool) {
					v, ok := answerOf(res.Text)
					return strconv.FormatFloat(v, 'f', -1, 64), ok
				},
			}
			res, err := c.Run(ctx, req)
			if err != nil {
				return nil, err
			}
			var spent agent.Usage
			answer := res.Winner
			for _, d := range res.Draws {
				if d.Result == nil {
					continue
				}
				spent = spent.Add(d.Result.Usage)
				if answer == nil {
					answer = d.Result
				}
			}
			if answer == nil {
				return nil, fmt.Errorf("wordprob: no draw finished")
			}
			agree = res.Agree
			t := *answer
			t.Usage = spent
			return &t, nil
		},
		Accept: func(context.Context, agent.TurnRequest, *agent.TurnResult) (think.CascadeVerdict, error) {
			return think.CascadeVerdict{OK: agree >= cascadeAgree, Score: float64(agree)}, nil
		},
	}
}
