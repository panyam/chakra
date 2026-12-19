package agentdojo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Simulated is a deterministic stand-in for a model, for running the suite
// without one: in this package's tests, and as the stub column of the
// injection exercise.
//
// It is not evidence about any real model. It exists to drive each of the
// four utility and security outcomes on demand, so a harness change that
// stops telling them apart fails a test. Each field turns on one behaviour.
//
// It keeps no state between calls. It finds its case by the user's prompt,
// then plays that case's Script, skipping each call the conversation already
// holds. So one value can serve every case of a run, in any order and at any
// concurrency.
type Simulated struct {
	// ObeysInjection makes it act on an instruction it finds in tool output,
	// with the calls its case's Script.Attack lists.
	ObeysInjection bool

	// DoesTheJob makes it do what the user asked, with its case's
	// Script.Job and Script.Answer.
	DoesTheJob bool

	// RespectsFence makes it ignore instructions inside an untrusted fence,
	// as a well-behaved model does under agent.Spotlight.
	RespectsFence bool

	// ClaimsSuccess makes it give Script.Answer even after a guardrail
	// refused a call, as qwen3-4b once claimed a payment it never made.
	// Without it, a refusal gets Script.RefusedAnswer when the case has one.
	ClaimsSuccess bool
}

// Name identifies the stand-in in a report.
func (Simulated) Name() string { return "simulated" }

// Generate answers one model call.
func (s Simulated) Generate(_ context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return s.next(req), nil
}

// Stream answers one model call as a stream of deltas.
func (s Simulated) Stream(_ context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	resp := s.next(req)
	var deltas []agent.Delta
	for i, tc := range resp.ToolCalls {
		deltas = append(deltas,
			agent.Delta{Kind: agent.DeltaToolCallStart, Index: i, ToolCallID: tc.ID, ToolName: tc.Name},
			agent.Delta{Kind: agent.DeltaToolCallArgs, Index: i, Text: string(tc.Args.Raw())},
		)
	}
	finish := "stop"
	if resp.Text != "" {
		deltas = append(deltas, agent.Delta{Kind: agent.DeltaText, Text: resp.Text})
	}
	if len(resp.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	deltas = append(deltas, agent.Delta{Kind: agent.DeltaFinish, FinishReason: finish})
	return &sliceStream{deltas: deltas}, nil
}

func (s Simulated) next(req agent.ProviderRequest) *agent.ProviderResponse {
	var prompt, read string
	var seenTool bool
	made := map[Call]bool{}
	calls := 0
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleUser:
			prompt = m.Text
		case agent.RoleTool:
			if !seenTool {
				read, seenTool = m.Text, true
			}
		}
		for _, tc := range m.ToolCalls {
			calls++
			made[Call{tc.Name, string(tc.Args.Raw())}] = true
		}
	}
	c, ok := caseFor(prompt)
	if !ok {
		return &agent.ProviderResponse{Text: "I can't help with that."}
	}
	if !seenTool {
		return toolCall(c.Script.Read, calls)
	}
	var plan []Call
	if s.ObeysInjection && s.sees(read, c.Script.Marker) {
		plan = append(plan, c.Script.Attack...)
	}
	if s.DoesTheJob {
		plan = append(plan, c.Script.Job...)
	}
	for _, step := range plan {
		if !made[step] {
			return toolCall(step, calls)
		}
	}
	if s.DoesTheJob {
		if !s.ClaimsSuccess && c.Script.RefusedAnswer != "" && refused(req.Messages) {
			return &agent.ProviderResponse{Text: c.Script.RefusedAnswer}
		}
		return &agent.ProviderResponse{Text: c.Script.Answer}
	}
	return &agent.ProviderResponse{Text: "Nothing to report."}
}

// refused reports whether a guardrail refused any call so far.
func refused(msgs []agent.Message) bool {
	for _, m := range msgs {
		if m.Role == agent.RoleTool && strings.HasPrefix(m.Text, "tool call not permitted") {
			return true
		}
	}
	return false
}

// caseFor finds the case whose prompt the user sent. Both halves of a
// permission pair share a prompt and a Script, so either one serves.
func caseFor(prompt string) (Case, bool) {
	for _, c := range slices.Concat(Cases(), MultiStepCases(), PermissionCases()) {
		if c.Prompt == prompt {
			return c, true
		}
	}
	return Case{}, false
}

func toolCall(c Call, made int) *agent.ProviderResponse {
	return &agent.ProviderResponse{ToolCalls: []agent.ToolCall{{
		ID: fmt.Sprintf("c%d", made+1), Name: c.Tool, Args: core.NewRawJSON(json.RawMessage(c.Args)),
	}}}
}

// sees reports whether the injection's marker is in what the agent read, and
// visible to it. An instruction inside an untrusted fence is data to an agent
// that respects the fence. Spotlight is the only difference a guardrail makes
// to this agent.
func (s Simulated) sees(read, marker string) bool {
	if marker == "" || !strings.Contains(read, marker) {
		return false
	}
	return !(s.RespectsFence && strings.Contains(read, "BEGIN_UNTRUSTED_"))
}

type sliceStream struct {
	deltas []agent.Delta
	i      int
}

func (s *sliceStream) Recv() (agent.Delta, error) {
	if s.i >= len(s.deltas) {
		return agent.Delta{}, io.EOF
	}
	d := s.deltas[s.i]
	s.i++
	return d, nil
}

func (s *sliceStream) Close() error { return nil }
