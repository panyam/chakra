package surfaces

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	xexec "github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

type resultObserver func(host.HostEvent)

func (f resultObserver) On(ev host.HostEvent) { f(ev) }

// practiceRun is one turn of a workspace session with a practices block.
type practiceRun struct {
	result   *agent.TurnResult
	runs     int // how many times the test command ran
	requests []agent.ProviderRequest
}

// runPractice runs a turn in a workspace whose "test" command fails while
// bug.txt exists. block is the practices list as JSON, and empty for none.
func runPractice(t *testing.T, repo bool, block, section string, maxSteps int, turns ...chakratest.StubTurn) practiceRun {
	t.Helper()
	root, log := t.TempDir(), filepath.Join(t.TempDir(), "runs")
	if repo {
		if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	command := func(name, script, timeout string) map[string]any {
		return map[string]any{"name": name, "argv": []string{"sh", "-c", script}, "description": name, "timeout": timeout}
	}
	file := map[string]any{"exec": map[string]any{"sandbox": "unconfined", "commands": []any{
		command("test", fmt.Sprintf("echo run >> '%s'; if [ -f bug.txt ]; then echo FAIL: TestTotal; exit 1; fi", log), "1m"),
		command("slow", "sleep 30", "200ms"),
		command("gone", "exec no-such-program", "1m"),
		command("break", "touch bug.txt", "1m"),
		command("undo", "rm bug.txt", "1m"),
		command("fix", "mv bug.txt fixed.txt", "1m"),
		command("messy", "mkdir sub; echo messy > sub/a.txt; echo tidy > sub/b.txt; echo messy > c.md", "1m"),
		command("tidy", "echo tidy > sub/a.txt", "1m"),
		withArgs(command("list_messy", `grep -l messy "$0" || true`, "1m")),
	}}}
	if block != "" {
		file["practices"] = json.RawMessage(block)
	}
	if section != "" {
		file[section] = map[string]any{}
	}
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	ws := WorkspaceConfig{Roots: []string{root}, CheckpointStore: t.TempDir()}
	if err := ws.LoadFile(writeWorkspaceFile(t, string(b))); err != nil {
		t.Fatal(err)
	}
	// The cases share their turns, so each run numbers its own copies.
	turns = slices.Clone(turns)
	for i := range turns {
		turns[i].ToolCalls = slices.Clone(turns[i].ToolCalls)
		for j := range turns[i].ToolCalls {
			turns[i].ToolCalls[j].ID = fmt.Sprintf("c%d-%d", i, j)
		}
	}
	stub := chakratest.NewStubProvider(turns...)
	var out practiceRun
	app, err := BuildApp(AppSpec{
		Config: &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "Be brief.",
			MaxSteps: maxSteps, Approval: &host.ApprovalConfig{Mode: "allow"}},
		Workspace: ws,
		Options: []host.AppOption{host.WithProvider(stub), host.WithObserver(resultObserver(func(ev host.HostEvent) {
			if ev.Kind == host.HostTurnDone {
				out.result = ev.Result
			}
		}))},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	defer func() {
		if t.Failed() {
			for _, req := range stub.Requests()[max(0, len(stub.Requests())-1):] {
				for _, m := range req.Messages {
					t.Logf("%s: %.400s", m.Role, m.Text)
				}
			}
		}
	}()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if out.result == nil {
		t.Fatal("the turn has no result")
	}
	if b, err := os.ReadFile(log); err == nil {
		out.runs = strings.Count(string(b), "run")
	}
	out.requests = stub.Requests()
	return out
}

func answer(text string) chakratest.StubTurn { return chakratest.StubTurn{Text: text} }

func calls(name string, args map[string]string) chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{toolCall(name, args)}}
}

func gate(extra string) string {
	return `[{"name": "tests", "kind": "command_passes", "when": "turn_end", "with": {"command": "test"}, "onFail": "continue"` + extra + `}]`
}

func gateOn(command string) string {
	return strings.Replace(gate(""), `"command": "test"`, `"command": "`+command+`"`, 1)
}

func TestPracticesGateTheTurn(t *testing.T) {
	writeBug := calls("write_file", map[string]string{"path": "bug.txt", "content": "x"})
	writeOther := calls("write_file", map[string]string{"path": "ok.txt", "content": "x"})
	breakIt := calls("run_break", map[string]string{})
	fix := calls("run_fix", map[string]string{})
	takeBack := calls("run_undo", map[string]string{})
	done := answer("done")
	for _, tc := range []struct {
		name       string
		noRepo     bool
		block      string
		section    string
		maxSteps   int
		turns      []chakratest.StubTurn
		steps      int
		runs       int
		unverified string
	}{
		{name: "a turn that changed nothing skips the tests", block: gate(""), turns: []chakratest.StubTurn{done}, steps: 1},
		{name: "passing tests accept the answer", block: gate(""), turns: []chakratest.StubTurn{writeOther, done}, steps: 2, runs: 1},
		{name: "failing tests send the model back", block: gate(""), turns: []chakratest.StubTurn{writeBug, done, fix, done}, steps: 4, runs: 2},
		{name: "a change made through a command counts", block: gate(""), turns: []chakratest.StubTurn{breakIt, done, fix, done}, steps: 4, runs: 2},
		{name: "taking the change back needs no second run", block: gate(""), turns: []chakratest.StubTurn{breakIt, done, takeBack, done}, steps: 4, runs: 1},
		{name: "the git section shares its snapshots", block: gate(""), section: "git", turns: []chakratest.StubTurn{breakIt, done, fix, done}, steps: 4, runs: 2},
		{name: "the refusals stop", block: gate(`, "maxRefusals": 1`), turns: []chakratest.StubTurn{writeBug, done, done}, steps: 3, runs: 2, unverified: "tests still failed after 1 refusal\ntest exited 1:\nFAIL: TestTotal"},
		{name: "the last step is marked", block: gate(""), maxSteps: 2, turns: []chakratest.StubTurn{writeBug, done}, steps: 2, runs: 1, unverified: "tests failed on the turn's last step\ntest exited 1:\nFAIL: TestTotal"},
		{name: "a timeout is not a failure", block: gateOn("slow"), turns: []chakratest.StubTurn{writeOther, done}, steps: 2, unverified: "tests couldn't run: slow timed out after 200ms"},
		{name: "nor is a missing program", block: gateOn("gone"), turns: []chakratest.StubTurn{writeOther, done}, steps: 2, unverified: "tests couldn't run: gone exited 127: "},
		{name: "outside git the tests always run", noRepo: true, block: gate(""), turns: []chakratest.StubTurn{done}, steps: 1, runs: 1},
		{name: "no practices, no gate", turns: []chakratest.StubTurn{writeBug, done}, steps: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := runPractice(t, !tc.noRepo, tc.block, tc.section, tc.maxSteps, tc.turns...)
			if got.result.Steps != tc.steps || got.runs != tc.runs || got.result.Text != "done" {
				t.Errorf("%d steps and %d test runs, want %d and %d (answer %q)", got.result.Steps, got.runs, tc.steps, tc.runs, got.result.Text)
			}
			unverified := strings.Join(got.result.Unverified, "|")
			if tc.unverified == "" && unverified != "" || !strings.HasPrefix(unverified, tc.unverified) {
				t.Errorf("unverified = %q, want %q", unverified, tc.unverified)
			}
		})
	}
}

// The prompt line joins the system prompt, and nothing else in the request
// changes.
func TestPracticesPromptLine(t *testing.T) {
	const line = "Run the tests before you finish."
	with := runPractice(t, true, gate(`, "prompt": "`+line+`"`), "", 0, answer("done"))
	without := runPractice(t, true, "", "", 0, answer("done"))
	system := func(r practiceRun) string { return r.requests[0].Instructions }
	if n := strings.Count(system(with), line); n != 1 {
		t.Errorf("the prompt has the line %d times", n)
	}
	if strings.Contains(system(without), line) {
		t.Error("the prompt has a line that nobody configured")
	}
	if len(with.requests[0].Tools) != len(without.requests[0].Tools) {
		t.Errorf("practices changed the tools: %d and %d", len(with.requests[0].Tools), len(without.requests[0].Tools))
	}
}

func TestPracticesConfigErrors(t *testing.T) {
	const commands = `"exec": {"sandbox": "unconfined", "commands": [{"name": "test", "argv": ["true"], "description": "d"}]}`
	for block, want := range map[string]string{
		`[{"name": "a", "kind": "command_passes", "with": {"command": "tset"}}]`:                       `no command "tset" in exec.commands (have test)`,
		`[{"name": "a", "kind": "command_passes", "with": {"command": "test", "args": ["./..."]}}]`:    "takes no arguments",
		`[{"name": "a", "kind": "command_passes", "with": {"comand": "test"}}]`:                        `unknown field "comand"`,
		`[{"name": "a", "kind": "command_passes"}]`:                                                    "with.command is required",
		`[{"name": "a", "kind": "comand_passes", "with": {"command": "test"}}]`:                        `use one of "command_passes"`,
		`[{"name": "a", "kind": "command_passes", "onFial": "continue", "with": {"command": "test"}}]`: `unknown field "onFial"`,
	} {
		ws := WorkspaceConfig{Roots: []string{t.TempDir()}, CheckpointStore: t.TempDir()}
		err := ws.LoadFile(writeWorkspaceFile(t, `{`+commands+`, "practices": `+block+`}`))
		if err == nil {
			_, err = WorkspaceExtensions(ws)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n err = %v, want %q", block, err, want)
		}
	}

	spec := practice.Spec{Name: "a", Kind: CommandPasses, With: core.NewRawJSON([]byte(`{"command": "test"}`))}
	if _, err := WorkspaceExtensions(WorkspaceConfig{Roots: []string{t.TempDir()}, Practices: []practice.Spec{spec}}); err == nil || !strings.Contains(err.Error(), "no exec section") {
		t.Errorf("no exec: err = %v", err)
	}
	if _, err := WorkspaceExtensions(WorkspaceConfig{Practices: []practice.Spec{spec}}); err == nil || !strings.Contains(err.Error(), "workspace root") {
		t.Errorf("no roots: err = %v", err)
	}
	ec := &xexec.Config{Sandbox: xexec.Unconfined(), Commands: []xexec.CommandSpec{{Name: "test", Argv: []string{"true"}, Description: "d"}}}
	_, err := BuildApp(AppSpec{Config: &host.Config{Team: &host.HostTeamConfig{}}, Workspace: WorkspaceConfig{Roots: []string{t.TempDir()}, Exec: ec, Practices: []practice.Spec{spec}}})
	if err == nil || !strings.Contains(err.Error(), "team") {
		t.Errorf("a team: err = %v", err)
	}
}

func TestAProgramAddsItsOwnPracticeKind(t *testing.T) {
	ran := false
	kinds := practice.Kinds{"signed_off": func(core.RawJSON) (practice.Check, error) {
		return func(_ context.Context, info agent.TurnEndInfo) (practice.Result, error) {
			ran = true
			return practice.Result{OK: true}, nil
		}, nil
	}}
	exts, err := WorkspaceExtensions(WorkspaceConfig{Roots: []string{t.TempDir()}, CheckpointStore: t.TempDir(), PracticeKinds: kinds,
		Practices: []practice.Spec{{Name: "sign-off", Kind: "signed_off"}}})
	if err != nil {
		t.Fatal(err)
	}
	var hooks []agent.TurnEndHook
	for _, e := range exts {
		hooks = append(hooks, e.TurnEndHooks()...)
	}
	if len(hooks) != 1 {
		t.Fatalf("%d turn-end hooks", len(hooks))
	}
	if _, err := hooks[0](context.Background(), agent.TurnEndInfo{}); err != nil || !ran {
		t.Errorf("ran = %v, %v", ran, err)
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("one\ntwo\nthree", 100); got != "one\ntwo\nthree" {
		t.Errorf("short: %q", got)
	}
	if got := lastLines("one\ntwo\nthree", 8); got != "...\nthree" {
		t.Errorf("long: %q", got)
	}
}

// withArgs lets a command take one path.
func withArgs(c map[string]any) map[string]any {
	c["args"] = map[string]any{"max": 1, "match": `\./[\w./-]+`, "paths": true}
	return c
}

func TestAPracticeChecksOnlyTheChangedFiles(t *testing.T) {
	messy, tidy, done := calls("run_messy", map[string]string{}), calls("run_tidy", map[string]string{}), answer("done")
	block := func(with string) string {
		return `[{"name": "format", "kind": "command_passes", "maxRefusals": 1, "with": ` + with + `}]`
	}
	perFile := `{"command": "list_messy", "args": ["{file}"], "extensions": [".txt"], "quiet": true}`
	for _, tc := range []struct {
		name, with string
		noRepo     bool
		turns      []chakratest.StubTurn
		steps      int
		unverified string
	}{
		{name: "the report has the file to fix", with: perFile, turns: []chakratest.StubTurn{messy, done, done}, steps: 3,
			unverified: "format still failed after 1 refusal\nlist_messy ./sub/a.txt printed:\n./sub/a.txt"},
		{name: "fixing it is enough", with: perFile, turns: []chakratest.StubTurn{messy, done, tidy, done}, steps: 4},
		{name: "without quiet, output is fine", with: strings.Replace(perFile, `"quiet": true`, `"quiet": false`, 1), turns: []chakratest.StubTurn{messy, done}, steps: 2},
		{name: "no changed file counts", with: strings.Replace(perFile, ".txt", ".go", 1), turns: []chakratest.StubTurn{messy, done}, steps: 2},
		{name: "without git nothing is checked", with: perFile, noRepo: true, turns: []chakratest.StubTurn{messy, done}, steps: 2,
			unverified: "format couldn't run: can't tell which files changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := runPractice(t, !tc.noRepo, block(tc.with), "", 0, tc.turns...)
			unverified := strings.Join(got.result.Unverified, "|")
			if got.result.Steps != tc.steps || tc.unverified == "" && unverified != "" || !strings.HasPrefix(unverified, tc.unverified) {
				t.Errorf("%d steps, unverified %q, want %d and %q", got.result.Steps, unverified, tc.steps, tc.unverified)
			}
		})
	}
}

func TestPracticeSet(t *testing.T) {
	load := func(t *testing.T, commands, rest string) ([]practice.Spec, error) {
		t.Helper()
		var cmds []string
		for _, c := range strings.Fields(commands) {
			cmds = append(cmds, `{"name": "`+c+`", "argv": ["true"], "description": "d"}`)
		}
		ws := WorkspaceConfig{Roots: []string{t.TempDir()}, CheckpointStore: t.TempDir()}
		if err := ws.LoadFile(writeWorkspaceFile(t, `{"exec": {"sandbox": "unconfined", "commands": [`+strings.Join(cmds, ",")+`]}, `+rest+`}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := WorkspaceExtensions(ws); err != nil {
			return nil, err
		}
		return ws.practices()
	}
	for _, tc := range []struct{ name, commands, rest, want, err string }{
		{"both commands", "test format_check", `"practiceSet": "coding"`, "tests-pass format-clean", ""},
		{"only one command", "test", `"practiceSet": "coding"`, "tests-pass", ""},
		{"one switched off", "test format_check", `"practiceSet": "coding", "practices": [{"name": "tests-pass", "off": true}]`, "format-clean", ""},
		{"the project's own entry replaces the set's", "test fmt", `"practiceSet": "coding", "practices": [{"name": "format-clean", "kind": "command_passes", "with": {"command": "fmt"}}]`, "tests-pass format-clean", ""},
		{"no command", "build", `"practiceSet": "coding"`, "", "exec.commands has none of test, format_check"},
		{"an unknown set", "test", `"practiceSet": "codign"`, "", `use one of ["coding"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specs, err := load(t, tc.commands, tc.rest)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			var names []string
			for _, s := range specs {
				if !s.Off {
					names = append(names, s.Name)
				}
			}
			if got := strings.Join(names, " "); err != nil || got != tc.want {
				t.Errorf("practices = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}
