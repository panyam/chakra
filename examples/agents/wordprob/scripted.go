package wordprob

import (
	"context"
	"strconv"
	"strings"

	"github.com/panyam/chakra"
)

// Scripted is a stand-in model for CI. It answers the even-numbered problems
// right and the odd ones one too high, so the bare step passes half. Only a
// live run says what a real model does.
func Scripted() agent.Provider { return scripted{} }

type scripted struct{}

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(s.reply(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(s.reply(req)).Generate(ctx, req)
}

func (scripted) reply(req agent.ProviderRequest) agent.StubTurn {
	ps, _ := problems()
	more, _ := mathProblems()
	ps = append(ps, more...)
	for _, m := range req.Messages {
		if m.Role != agent.RoleUser {
			continue
		}
		for _, p := range ps {
			if !strings.Contains(m.Text, p.Question) {
				continue
			}
			ans := p.Answer
			if p.ID%2 == 1 {
				n, _ := strconv.ParseFloat(p.Answer, 64)
				ans = strconv.FormatFloat(n+1, 'f', -1, 64)
			}
			return agent.StubTurn{Text: "Answer: " + ans}
		}
	}
	return agent.StubTurn{Text: "I don't know."}
}
