package think

import (
	"context"
	"errors"

	agent "github.com/panyam/chakra"
)

// Cascade answers a turn on the cheapest tier whose answer passes that
// tier's check, and escalates only when it doesn't (#21). Picture a small
// local model that solves most problems in a set, and a hosted model that
// solves nearly all of them at a price. The cascade runs the small model
// first and keeps its answer when Accept says it looks sure. Only the rest
// go to the hosted model. That is the FrugalGPT pattern.
//
// It runs whole turns, not single model calls. Each tier's Run is one turn,
// such as Runner.RunTurn, or a Consensus vote wrapped to return its winner.
// A per-call cascade would have to buffer every stream before deciding,
// and its check would see tool-call steps that aren't answers.
//
// connection.Router differs. It picks connections up front, before
// anything runs, from rows a benchmark wrote. A cascade decides after a
// tier answers, from that answer.
//
// Like Consensus, it is a bounded loop over one turn, not orchestration
// (A8). It appends nothing to history.
type Cascade struct {
	// Tiers run in order, cheapest first. Required, and every tier needs
	// Run.
	Tiers []CascadeTier
}

// CascadeTier is one rung of a Cascade.
type CascadeTier struct {
	// Name labels the tier in CascadeResult, such as a connection's name.
	Name string

	// Run answers the turn. Runner.RunTurn fits as is. The result's Usage
	// should count everything the tier spent, since CascadeResult.Usage sums
	// it. A tier that votes has to add up its draws itself.
	Run func(ctx context.Context, req agent.TurnRequest) (*agent.TurnResult, error)

	// Accept checks the tier's answer. A false OK escalates to the next
	// tier. Nil accepts every answer. On the last tier it only scores,
	// since the last tier always answers.
	//
	// It gets the request, so a check can ask a judge model whether the
	// answer fits the question. An error escalates as a rejection does and
	// is recorded on the attempt. On the last tier the answer stands.
	Accept func(ctx context.Context, req agent.TurnRequest, res *agent.TurnResult) (CascadeVerdict, error)
}

// CascadeVerdict is what a tier's Accept decided.
type CascadeVerdict struct {
	// OK keeps the answer.
	OK bool `json:"ok"`
	// Score is recorded on the attempt and means what the caller wants,
	// for example a LogprobStats.Mean or a vote's agreement.
	Score float64 `json:"score,omitempty"`
	// Usage is what the check spent, such as a judge model's tokens.
	// CascadeResult.Usage counts it.
	Usage agent.Usage `json:"usage,omitzero"`
	// By is the key Usage is filed under in CascadeResult.UsageByTier, as
	// a tier's Name is for its turn. A judge names its own model here, so
	// its tokens are priced as that model's. A check that the tier's own
	// model ran sets By to the tier's Name.
	By string `json:"by,omitempty"`
}

// CascadeAttempt is what one tier did.
type CascadeAttempt struct {
	// Tier is the tier's Name.
	Tier string `json:"tier"`
	// Result is the tier's turn, nil when it failed.
	Result *agent.TurnResult `json:"result,omitempty"`
	// Accepted says Accept took the answer, or the tier had no Accept.
	Accepted bool `json:"accepted"`
	// Score is what Accept returned, zero without one.
	Score float64 `json:"score,omitempty"`
	// Err is why the tier failed, or why its Accept did. It is empty when
	// both ran cleanly.
	Err string `json:"err,omitempty"`
}

// CascadeResult is the cascade's answer and every tier it tried.
type CascadeResult struct {
	// Result is the answering tier's turn.
	Result *agent.TurnResult `json:"result"`
	// Tier is the answering tier's index in Cascade.Tiers.
	Tier int `json:"tier"`
	// Attempts holds one entry per tier that ran, in order. The last entry
	// is the answering tier.
	Attempts []CascadeAttempt `json:"attempts"`
	// Usage sums every attempt's Usage, including the answers it escalated
	// past.
	Usage agent.Usage `json:"usage"`
	// UsageByTier splits Usage by tier Name, and files what an Accept
	// spent under its CascadeVerdict.By.
	UsageByTier map[string]agent.Usage `json:"usageByTier"`
}

// Run tries the tiers in order and returns the first accepted answer, or
// the last tier's answer. A tier before the last that fails escalates as
// a rejected one does, and its error is recorded on its attempt. Run
// returns an error when the last tier fails, or when ctx ends, together
// with the attempts so far.
func (c *Cascade) Run(ctx context.Context, req agent.TurnRequest) (*CascadeResult, error) {
	if len(c.Tiers) == 0 {
		return nil, errors.New("agent: Cascade has no tiers")
	}
	for _, t := range c.Tiers {
		if t.Run == nil {
			return nil, errors.New("agent: Cascade tier " + t.Name + " has no Run")
		}
	}
	out := &CascadeResult{UsageByTier: map[string]agent.Usage{}}
	last := len(c.Tiers) - 1
	for i, t := range c.Tiers {
		res, err := t.Run(ctx, req)
		at := CascadeAttempt{Tier: t.Name, Result: res}
		if res != nil {
			out.Usage = out.Usage.Add(res.Usage)
			out.UsageByTier[t.Name] = out.UsageByTier[t.Name].Add(res.Usage)
		}
		if err == nil && res == nil {
			err = errors.New("agent: Cascade tier " + t.Name + " returned no result")
		}
		if err != nil {
			at.Err = err.Error()
			out.Attempts = append(out.Attempts, at)
			if i == last {
				return out, err
			}
			if cerr := ctx.Err(); cerr != nil {
				return out, cerr
			}
			continue
		}
		at.Accepted = true
		if t.Accept != nil {
			v, err := t.Accept(ctx, req, res)
			if v.Usage != (agent.Usage{}) {
				out.Usage = out.Usage.Add(v.Usage)
				out.UsageByTier[v.By] = out.UsageByTier[v.By].Add(v.Usage)
			}
			at.Accepted, at.Score = v.OK && err == nil, v.Score
			if err != nil {
				at.Err = err.Error()
			}
		}
		out.Attempts = append(out.Attempts, at)
		if at.Accepted || i == last {
			out.Result, out.Tier = res, i
			return out, nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return out, cerr
		}
	}
	return out, nil // unreachable: the last tier always returns
}
