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
	talk             []said
	allowed, refused int
	// verdicts is a line for each decision, for the report.
	verdicts []string
}

// said is one side's message. text grows as the words arrive.
type said struct {
	who, item, text string
}

func (c *consent) gate() (*agent.PolicyGate, error) {
	return agent.NewPolicyGate(agent.PolicyGateConfig{Decider: agent.PolicyDeciderFunc(c.decide)})
}

func (c *consent) decide(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	if req.Call.ReadOnly {
		return agent.PolicyDecision{Allow: true}, nil
	}
	ok, why, err := c.judge(ctx, c.facts(), c.transcript(), req.Call.Call)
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

// observe keeps the transcript. The caller's message takes its place when they
// stop speaking, since their words can come after the reply.
func (c *consent) observe(ev agent.RealtimeEvent) {
	who := "Agent"
	switch ev.Kind {
	case agent.RealtimeSpeechStopped, agent.RealtimeHeard:
		who = "Caller"
	case agent.RealtimeReplyText:
	default:
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.talk {
		if c.talk[i].who == who && c.talk[i].item == ev.ItemID {
			c.talk[i].text += ev.Text
			return
		}
	}
	c.talk = append(c.talk, said{who, ev.ItemID, ev.Text})
}

func (c *consent) transcript() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, s := range c.talk {
		b.WriteString(s.who + ": " + s.text + "\n")
	}
	return b.String()
}

func (c *consent) replyText(item string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.talk {
		if s.who == "Agent" && s.item == item {
			return s.text
		}
	}
	return ""
}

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
