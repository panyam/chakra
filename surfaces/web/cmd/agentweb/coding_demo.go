package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// codingDemoProvider is the scripted model behind --coding-demo. It knows
// one task: examples/coding-harness's fixture, where Sum's loop skips the
// first element. Each turn it posts a plan, reads stats/stats.go, runs the
// tests, patches the loop, runs the tests again and answers. A step whose
// tool the session doesn't offer is skipped. When the read shows the loop
// already fixed, as on a second turn, it skips the patch and says so. It
// works out its next step from the messages since the last user message,
// so it holds no state and never runs out of turns.
type codingDemoProvider struct{}

const (
	demoBuggyLoop = "for i := 1; i < len(xs); i++ {"
	demoPatch     = "*** Begin Patch\n*** Update File: stats/stats.go\n@@ func Sum(xs []int) int {\n-\tfor i := 1; i < len(xs); i++ {\n+\tfor i := 0; i < len(xs); i++ {\n*** End Patch"
)

// codingDemoStep is one tool call in the script. want reports whether the
// step runs, given the results so far, keyed by step name.
type codingDemoStep struct {
	name string
	tool string
	args any
	want func(results map[string]string) bool
}

func demoPlan(status string) map[string]any {
	steps := []string{"Read stats.go", "Run go test ./...", "Fix Sum", "Run go test ./... again"}
	plan := make([]map[string]string, len(steps))
	for i, s := range steps {
		plan[i] = map[string]string{"step": s, "status": status}
	}
	return map[string]any{"plan": plan}
}

func readSawBug(r map[string]string) bool { return strings.Contains(r["read"], demoBuggyLoop) }

var codingDemoScript = []codingDemoStep{
	{name: "plan", tool: "update_plan", args: demoPlan("pending")},
	{name: "read", tool: "read_file", args: map[string]any{"path": "stats/stats.go"}},
	{name: "test", tool: "shell", args: map[string]any{"command": []string{"go", "test", "./..."}}},
	{name: "patch", tool: "apply_patch", args: map[string]any{"input": demoPatch}, want: readSawBug},
	{name: "retest", tool: "shell", args: map[string]any{"command": []string{"go", "test", "./..."}},
		want: func(r map[string]string) bool { _, ok := r["patch"]; return ok }},
	{name: "done", tool: "update_plan", args: demoPlan("completed"),
		want: func(r map[string]string) bool { _, ok := r["patch"]; return ok }},
}

// next returns the response for req: the next step's tool call, or the
// closing answer once the script is through.
func (codingDemoProvider) next(req agent.ProviderRequest) *agent.ProviderResponse {
	offered := map[string]bool{}
	for _, t := range req.Tools {
		offered[t.Name] = true
	}
	start, turn := 0, 0
	for i, m := range req.Messages {
		if m.Role == agent.RoleUser {
			start, turn = i+1, turn+1
		}
	}
	// Call ids carry the turn number, so a second turn's calls don't match
	// the first turn's results.
	prefix := fmt.Sprintf("demo-%d-", turn)
	results := map[string]string{}
	for _, m := range req.Messages[start:] {
		if m.Role == agent.RoleTool && strings.HasPrefix(m.ToolCallID, prefix) {
			results[strings.TrimPrefix(m.ToolCallID, prefix)] = m.Text
		}
	}
	for _, s := range codingDemoScript {
		if _, done := results[s.name]; done || !offered[s.tool] || (s.want != nil && !s.want(results)) {
			continue
		}
		raw, _ := json.Marshal(s.args)
		return &agent.ProviderResponse{
			ToolCalls:    []agent.ToolCall{{ID: prefix + s.name, Name: s.tool, Args: core.NewRawJSON(raw)}},
			FinishReason: "tool_calls",
			Usage:        &agent.Usage{InputTokens: 800, OutputTokens: 40},
		}
	}
	return &agent.ProviderResponse{Text: codingDemoAnswer(results), FinishReason: "stop", Usage: &agent.Usage{InputTokens: 900, OutputTokens: 60}}
}

func codingDemoAnswer(results map[string]string) string {
	read, readDone := results["read"]
	switch {
	case !readDone:
		return "I'm the scripted coding model, and this session offers no read_file tool, so there's nothing I can do. Run agentweb with a real model to work on this repository."
	case !strings.Contains(read, "func Sum"):
		return "I'm the scripted coding model, and I only know examples/coding-harness's fixture. This workspace has no stats/stats.go. Run agentweb with a real model to work on it."
	case readSawBug(results):
		return "Fixed Sum's loop in stats/stats.go. It started at index 1, so it skipped the first element. It starts at 0 now, and go test ./... passes."
	default:
		return "Sum's loop in stats/stats.go already starts at 0, so there was nothing to fix. I'm the scripted coding model, and that bug is the only task I know."
	}
}

func (p codingDemoProvider) Generate(_ context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return p.next(req), nil
}

func (p codingDemoProvider) Stream(_ context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return newResponseStream(p.next(req)), nil
}

// responseStream plays a finished ProviderResponse as deltas. It streams
// the text word by word, then each tool call, then usage and the finish.
type responseStream struct {
	deltas []agent.Delta
}

func newResponseStream(r *agent.ProviderResponse) *responseStream {
	var ds []agent.Delta
	for _, w := range strings.Fields(r.Text) {
		ds = append(ds, agent.Delta{Kind: agent.DeltaText, Text: w + " "})
	}
	for i, c := range r.ToolCalls {
		ds = append(ds,
			agent.Delta{Kind: agent.DeltaToolCallStart, Index: i, ToolCallID: c.ID, ToolName: c.Name},
			agent.Delta{Kind: agent.DeltaToolCallArgs, Index: i, Text: string(c.Args.Raw())})
	}
	if r.Usage != nil {
		ds = append(ds, agent.Delta{Kind: agent.DeltaUsage, Usage: r.Usage})
	}
	ds = append(ds, agent.Delta{Kind: agent.DeltaFinish, FinishReason: r.FinishReason})
	return &responseStream{deltas: ds}
}

func (s *responseStream) Recv() (agent.Delta, error) {
	if len(s.deltas) == 0 {
		return agent.Delta{}, io.EOF
	}
	d := s.deltas[0]
	s.deltas = s.deltas[1:]
	if d.Kind == agent.DeltaText {
		time.Sleep(25 * time.Millisecond)
	}
	return d, nil
}

func (s *responseStream) Close() error { return nil }
