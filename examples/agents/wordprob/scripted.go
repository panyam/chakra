package wordprob

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Scripted is a stand-in model for CI. It has three habits, one for each
// step after bare to correct, so the ladder climbs 25, 40, 45, 50:
//
//   - Asked for the answer alone, it gets the odd-numbered problems wrong,
//     as a model does on a problem with several steps.
//   - Working step by step, it gets all but ten right. It slips on the
//     arithmetic of the problems whose ID ends in 1 or 6.
//   - With the calc tool, it computes the answer with the tool, which fixes
//     the slips on the problems ending in 6. On those ending in 1 it still
//     misreads the question, unless the draw is seeded with a seed other
//     than 0. So four of five draws in a vote get them right.
//
// Only a live run says what a real model does.
func Scripted() agent.Provider { return scripted{} }

type scripted struct{}

// ProviderCapabilities says the stand-in takes a seed, so the vote's draws
// differ.
func (scripted) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Seed: true}
}

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(s.reply(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(s.reply(req)).Generate(ctx, req)
}

func (scripted) reply(req agent.ProviderRequest) agent.StubTurn {
	p := theProblem(req.Messages)
	if p == nil {
		return agent.StubTurn{Text: "I don't know."}
	}
	n, _ := strconv.ParseFloat(p.Answer, 64)
	if strings.Contains(req.Instructions, calcRules) {
		if last := req.Messages[len(req.Messages)-1]; last.Role == agent.RoleTool {
			return agent.StubTurn{Text: "Answer: " + strings.TrimSpace(last.Text)}
		}
		if p.ID%10 == 1 && (req.Seed == nil || *req.Seed == 0) {
			n++
		}
		args, _ := json.Marshal(map[string]string{"expr": strconv.FormatFloat(n, 'f', -1, 64) + " * 1"})
		return agent.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "calc", Args: core.NewRawJSON(args)}}}
	}
	wrong := p.ID%2 == 1
	if strings.Contains(req.Instructions, "step by step") {
		wrong = p.ID%5 == 1
	}
	if wrong {
		n++
	}
	return agent.StubTurn{Text: "Answer: " + strconv.FormatFloat(n, 'f', -1, 64)}
}

// theProblem is the problem the conversation asks, or nil.
func theProblem(msgs []agent.Message) *problem {
	ps, _ := problems()
	for _, m := range msgs {
		if m.Role != agent.RoleUser {
			continue
		}
		for i := range ps {
			if strings.Contains(m.Text, ps[i].Question) {
				return &ps[i]
			}
		}
	}
	return nil
}
