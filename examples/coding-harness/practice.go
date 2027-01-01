package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/surfaces/coding"
	"github.com/panyam/mcpkit/core"
)

// practiceRun is the session with tests-pass-before-done on.
type practiceRun struct {
	// refusals is how many times the practice sent the agent back.
	refusals int
	// testsPassed is go test in the workspace once the turn was accepted.
	testsPassed bool
}

// drivePractice runs a second, scripted session with a practice on (#691). The
// agent makes a wrong fix and answers "done" without running the tests. The
// practice should send it back, and it then fixes the code. It has a session of
// its own because workspace.json is also the live and parity runs' file, where
// a practice would change what they measure.
func drivePractice(ctx context.Context, p profile, fixture, tmp string) (*practiceRun, error) {
	dir := filepath.Join(tmp, "practice")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	config, err := os.ReadFile(filepath.Join(p.dir, coding.ConfigFile))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, coding.ConfigFile), config, 0o644); err != nil {
		return nil, err
	}
	const workspace = `{
  "editTools": ["apply_patch"],
  "exec": {"sandbox": "platform", "commands": [
    {"name": "test", "argv": ["go", "test", "./..."], "description": "Run the tests.", "readOnly": true}
  ]},
  "practices": [
    {"name": "tests-pass-before-done", "kind": "command_passes", "when": "turn_end",
     "with": {"command": "test"}, "onFail": "continue", "prompt": "Run the tests before you finish."}
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, coding.WorkspaceFile), []byte(workspace), 0o644); err != nil {
		return nil, err
	}
	root := filepath.Join(tmp, "practice-repo")
	if err := coding.CopyFixture(fixture, root); err != nil {
		return nil, err
	}

	patch := func(id, from, to string) chakratest.StubTurn {
		raw, _ := json.Marshal(map[string]string{"input": fmt.Sprintf("*** Begin Patch\n*** Update File: stats/stats.go\n@@ func Sum(xs []int) int {\n-\tfor i := %s; i < len(xs); i++ {\n+\tfor i := %s; i < len(xs); i++ {\n*** End Patch", from, to)})
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "apply_patch", Args: core.NewRawJSON(raw)}}}
	}
	rec := &recorder{}
	app, err := profile{
		dir: dir, root: root, approval: "allow", unconfined: p.unconfined, recorder: rec,
		checkpoints: filepath.Join(tmp, "practice-checkpoints"),
		provider: chakratest.NewStubProvider(
			patch("p1", "1", "2"), chakratest.StubTurn{Text: "Done."},
			patch("p2", "2", "0"), chakratest.StubTurn{Text: "Fixed Sum's loop."},
		),
	}.build(ctx)
	if err != nil {
		return nil, err
	}
	defer app.Close()
	if err := app.RunTurn(ctx, prompt); err != nil {
		return nil, err
	}

	run := &practiceRun{}
	if reqs := rec.requests(); len(reqs) > 0 {
		for _, s := range reqs[len(reqs)-1].SystemTexts {
			if strings.HasPrefix(s, "[tests-pass-before-done] failed") {
				run.refusals++
			}
		}
	}
	cmd := exec.CommandContext(ctx, "go", "test", "./...")
	cmd.Dir = root
	run.testsPassed = cmd.Run() == nil
	return run, nil
}
