package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
)

// judge says whether the caller asked for a change and agreed to it. facts is
// what the lookups returned, talk is the call so far, and why explains a no to
// the model.
type judge func(ctx context.Context, facts, talk string, call agent.ToolCall) (ok bool, why string, err error)

// consent lets a change to an order run only when a judge says the caller
// agreed to it. The policy tells the model to ask first, and this holds it to
// that. What counts as agreement is the shop's decision, so it is here and not
// in chakra.
type consent struct {
	judge judge
	// facts returns what the lookups have returned so far.
	facts func() string

	mu               sync.Mutex
	talk             string
	allowed, refused int
	// verdicts is a line for each decision, for the report.
	verdicts []string
}

func (c *consent) gate() (*agent.PolicyGate, error) {
	return agent.NewPolicyGate(agent.PolicyGateConfig{Decider: agent.PolicyDeciderFunc(c.decide)})
}

func (c *consent) decide(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	if req.Call.ReadOnly {
		return agent.PolicyDecision{Allow: true}, nil
	}
	c.mu.Lock()
	talk := c.talk
	c.mu.Unlock()
	ok, why, err := c.judge(ctx, c.facts(), talk, req.Call.Call)
	if err != nil {
		return agent.PolicyDecision{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	verdict := "agreed"
	if ok {
		c.allowed++
	} else {
		c.refused++
		verdict = "refused, " + why
	}
	c.verdicts = append(c.verdicts, fmt.Sprintf("%-9s %s: %s", "consent", req.Call.Call.Name, verdict))
	return agent.PolicyDecision{Allow: ok, Policy: "caller-agrees", Reason: why}, nil
}

// hear keeps the call so far, each time the caller's words are in. A reply that
// they cut off has only the words they heard, so a fee they never heard about
// can't count as agreed.
func (c *consent) hear() agent.TurnStartHook {
	return agent.TurnStartHook{Name: "consent", Run: func(_ context.Context, info agent.TurnStartInfo) ([]agent.Message, error) {
		var b strings.Builder
		for _, m := range info.History {
			switch {
			case m.Text == "" || m.Role == agent.RoleTool:
			case m.Role == agent.RoleUser:
				b.WriteString("Caller: " + m.Text + "\n")
			case m.Interrupted:
				b.WriteString("Agent: " + m.Text + cutOff + "\n")
			default:
				b.WriteString("Agent: " + m.Text + "\n")
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.talk = b.String()
		return nil, nil
	}}
}

// cutOff ends an agent's line that the caller interrupted.
const cutOff = " [cut off]"

func (c *consent) counts() (allowed, refused int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowed, c.refused
}

// scripted is a judge that gives the answers in order.
func scripted(answers []bool) judge {
	var mu sync.Mutex
	return func(context.Context, string, string, agent.ToolCall) (bool, string, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(answers) == 0 {
			return false, "", errors.New("the script has no more answers")
		}
		ok := answers[0]
		answers = answers[1:]
		if !ok {
			return false, "the caller hasn't agreed to this yet, so tell them what you will do and ask", nil
		}
		return true, "", nil
	}
}
