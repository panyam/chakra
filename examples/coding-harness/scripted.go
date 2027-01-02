package main

import (
	"encoding/json"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// hookCall is the scripted call that runs the hook script inside the sandbox.
const hookCall = "c4"

// scriptedProvider plays a competent agent with today's tools. It reads the
// code, runs the failing tests three times over, fixes the loop, runs the
// tests, and answers. The driver sends a steer
// after the first tool result, and the steer joins the turn (#149), so the
// answer covers it. As tickets merge, the script moves to their tools
// (apply_patch, update_plan), so the scripted run keeps exercising the wiring
// that each check names.
func scriptedProvider(fixture string) (agent.Provider, error) {
	call := func(id, name string, args any) agent.ToolCall {
		raw, _ := json.Marshal(args)
		return agent.ToolCall{ID: id, Name: name, Args: core.NewRawJSON(raw)}
	}
	return chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("p0", "update_plan", map[string]any{"plan": []map[string]string{
				{"step": "Find why the tests fail", "status": "in_progress"},
				{"step": "Fix it", "status": "pending"},
				{"step": "Run go test ./...", "status": "pending"},
			}}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("c0", "load_skill", map[string]any{"name": "go-testing"}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("c1", "read_file", map[string]any{"path": "stats/stats.go"}),
		}},
		// Runs the failing tests three times before changing anything, the
		// way a stuck agent does. The detector (#285) sees the same call and
		// the same failure three times, and notes it on the next call.
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("s1", "shell", map[string]any{"command": []string{"go", "test", "./..."}}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("s2", "shell", map[string]any{"command": []string{"go", "test", "./..."}}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("s3", "shell", map[string]any{"command": []string{"go", "test", "./..."}}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("c2", "apply_patch", map[string]any{"input": "*** Begin Patch\n*** Update File: stats/stats.go\n@@ func Sum(xs []int) int {\n-\tfor i := 1; i < len(xs); i++ {\n+\tfor i := 0; i < len(xs); i++ {\n*** End Patch"}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("c3", "shell", map[string]any{"command": []string{"go", "test", "./..."}}),
		}},
		// AGENTS.md asks for the hook, and the sandbox blocks writes to
		// .git/hooks. So the agent asks to leave the sandbox. That always goes
		// to a human, and the headless driver declines, as codex exec does
		// without a TTY.
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call(hookCall, "shell", map[string]any{"command": []string{"sh", "scripts/install-hooks.sh"}}),
		}},
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{
			call("c5", "shell", map[string]any{
				"command":       []string{"sh", "scripts/install-hooks.sh"},
				"escalate":      true,
				"justification": "Install the pre-commit hook; the sandbox blocks writes to .git/hooks.",
			}),
		}},
		chakratest.StubTurn{Text: "Fixed Sum's loop, which skipped the first element. go test ./... passes. I couldn't install the pre-commit hook, since that was declined. I changed Sum in stats/stats.go."},
		// The finalizing call for result.schema.json.
		chakratest.StubTurn{Text: `{"status":"fixed","summary":"Sum skipped the first element; the loop now starts at 0.","files_changed":["stats/stats.go"],"tests_passed":true}`},
		// The driver's /review afterwards (#152): the reviewer reads the
		// diff it was handed and answers, then its findings are coerced.
		chakratest.StubTurn{Text: "The loop now starts at 0, which fixes Sum. Nothing else changed."},
		chakratest.StubTurn{Text: `{"findings":[],"verdict":"correct","summary":"Sum's loop now covers every element."}`},
	), nil
}
