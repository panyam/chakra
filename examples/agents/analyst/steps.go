package analyst

import (
	"context"
	"fmt"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/think"
)

// draws is how many drafts the vote step runs per question.
const draws = 3

// escalation is the model the frontier step hands a split vote to, and the
// name its usage counts under.
type escalation struct {
	provider agent.Provider
	name     string
}

// frontierOf is the run's first escalation, from MODELS= or the scripted
// stand-in.
func frontierOf(ctx context.Context) (*escalation, error) {
	ms := common.EscalationsOf(ctx)
	if len(ms) == 0 {
		return nil, fmt.Errorf("the frontier step needs a second model: run with MODELS=<base>,<frontier>, such as MODELS=haiku,sonnet")
	}
	return &escalation{provider: ms[0].Provider, name: ms[0].Name}, nil
}

// draftKey is a draft's vote: its final query's rows. A draft whose query
// is missing, fails or returns nothing agrees with no other.
func draftKey(d *database) func(*agent.TurnResult) (string, bool) {
	return func(res *agent.TurnResult) (string, bool) {
		q, ok := finalSQL(res.Text)
		if !ok {
			return "", false
		}
		r, err := d.query(context.Background(), q)
		if err != nil || r.empty() {
			return "", false
		}
		return r.key(), true
	}
}

// firstErr is the first failed draft's error.
func firstErr(ds []think.DrawResult) string {
	for _, d := range ds {
		if d.Err != "" {
			return d.Err
		}
	}
	return "no error recorded"
}

// vote runs each question's turn draws times, through think.Consensus, and
// answers with the draft whose rows most drafts share. With up set, a
// split vote goes to that model, which answers the question afresh. A
// vote with no finished draft fails with the first draft's error.
//
// The case's usage is every draft's, plus the frontier model's under its
// name. The events and the answer are the chosen draft's alone, so
// NoError judges the answer that was kept.
func vote(d *database, up *escalation) eval.Driver {
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		runner, err := agent.NewRunner(cfg)
		if err != nil {
			return nil, err
		}
		history := []agent.Message{{Role: agent.RoleUser, Text: s.Turns[0]}}
		events := map[int][]agent.Event{}
		c := think.Consensus{
			Runner: runner,
			Draws:  draws,
			Key:    draftKey(d),
			Emit:   func(e think.DrawEvent) { events[e.Draw] = append(events[e.Draw], e.Event) },
		}
		res, err := c.Run(ctx, agent.TurnRequest{History: history})
		if err != nil {
			return nil, err
		}
		var spent agent.Usage
		chosen := -1
		for i, dr := range res.Draws {
			if dr.Result == nil {
				continue
			}
			spent = spent.Add(dr.Result.Usage)
			if dr.Result == res.Winner || (res.Winner == nil && chosen < 0) {
				chosen = i
			}
		}
		usage := map[string]agent.Usage{"": spent}
		result := eval.Result{Case: eval.Case{Name: s.Name + "#1", Input: s.Turns[0]}}
		if chosen >= 0 {
			result.Turn, result.Events = res.Draws[chosen].Result, events[chosen]
		} else {
			result.Err = fmt.Errorf("analyst: no draft finished: %s", firstErr(res.Draws))
		}
		// Consensus calls a vote with no finished draft split too. Only
		// finished drafts that disagree go to the frontier model, so an
		// error such as a provider's 400 fails the case instead.
		if up != nil && res.Split && res.Counted > 0 {
			fcfg := cfg
			fcfg.Provider = up.provider
			fr, err := agent.NewRunner(fcfg)
			if err != nil {
				return nil, err
			}
			var fev []agent.Event
			turn, runErr := fr.Run(ctx, history, func(e agent.Event) { fev = append(fev, e) })
			if turn != nil {
				usage[up.name] = usage[up.name].Add(turn.Usage)
				result.Turn, result.Events = turn, fev
			}
			result.Err = runErr
		}
		if result.Turn != nil {
			t := *result.Turn
			t.UsageByModel = usage
			result.Turn = &t
		}
		return []eval.Result{result}, nil
	}
}
