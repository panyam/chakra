package main

import (
	"context"
	"fmt"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// scripted is the stand-in model. It finds the request in the conversation
// and plays that request's plan, one reply per model call, then says it's
// done. It knows only the session's requests.
type scripted struct {
	requests []request
	// pause slows each reply down, so a person on the demo page has time to
	// edit in the middle of a plan.
	pause time.Duration
}

func (s scripted) turn(ctx context.Context, req agent.ProviderRequest) (*chakratest.StubProvider, error) {
	select {
	case <-time.After(s.pause):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	replies, said := 0, ""
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleUser:
			replies, said = 0, m.Text
		case agent.RoleAssistant:
			replies++
		}
	}
	for _, r := range s.requests {
		if r.say != said {
			continue
		}
		if replies >= len(r.plan) {
			return chakratest.NewStubProvider(chakratest.StubTurn{Text: "Done."}), nil
		}
		calls := append([]agent.ToolCall(nil), r.plan[replies]...)
		for i := range calls {
			calls[i].ID = fmt.Sprintf("call-%d-%d", len(req.Messages), i)
		}
		return chakratest.NewStubProvider(chakratest.StubTurn{ToolCalls: calls}), nil
	}
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: "I'm a scripted model, and I only know the listed requests."}), nil
}

// Stream implements agent.Provider.
func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	p, err := s.turn(ctx, req)
	if err != nil {
		return nil, err
	}
	return p.Stream(ctx, req)
}

// Generate implements agent.Provider.
func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	p, err := s.turn(ctx, req)
	if err != nil {
		return nil, err
	}
	return p.Generate(ctx, req)
}
