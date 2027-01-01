package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// scripted is the stand-in model. It finds the request in the conversation
// and plays that request's plan, one reply per model call, then says it's
// done. It reads the newest version out of the results and nothing else. It
// knows only the session's requests.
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
		if len(r.plan[replies]) == 0 {
			return chakratest.NewStubProvider(chakratest.StubTurn{Text: "Done."}), nil
		}
		calls := append([]agent.ToolCall(nil), r.plan[replies]...)
		for i := range calls {
			calls[i].ID = fmt.Sprintf("call-%d-%d", len(req.Messages), i)
			if calls[i].Name != readTree {
				calls[i].Args = withVersion(calls[i].Args, lastVersion(req.Messages))
			}
		}
		return chakratest.NewStubProvider(chakratest.StubTurn{ToolCalls: calls}), nil
	}
	return chakratest.NewStubProvider(chakratest.StubTurn{Text: "I'm a scripted model, and I only know the listed requests."}), nil
}

var versionSeen = regexp.MustCompile(`version"?: ?"?(\d+-\w+)`)

// lastVersion is the version in the newest tool result, or "" before any.
func lastVersion(msgs []agent.Message) string {
	for _, m := range slices.Backward(msgs) {
		if all := versionSeen.FindAllStringSubmatch(m.Text, -1); m.Role == agent.RoleTool && len(all) > 0 {
			return all[len(all)-1][1]
		}
	}
	return ""
}

func withVersion(args core.RawJSON, version string) core.RawJSON {
	var m map[string]any
	if err := json.Unmarshal(args.Raw(), &m); err != nil {
		panic(err)
	}
	m["base_version"] = version
	raw, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return core.NewRawJSON(raw)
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
