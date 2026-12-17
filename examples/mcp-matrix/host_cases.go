package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/ext/skills"
	tasksext "github.com/panyam/mcpkit/ext/tasks"
	"github.com/panyam/mcpkit/server"
)

// The rows in this file cover what the host wires for a server beyond a
// plain tool call (#491). Sampling has no row, since SEP-2577 deprecates it
// in the 2026-07-28 spec.

// passphrase is what the scripted user types when a server asks.
const passphrase = "open sesame"

// typesPassphrase is the user for elicitation rows. It accepts every form
// and fills in the passphrase.
func typesPassphrase(_ context.Context, _ core.ElicitationRequest) (core.ElicitationResult, error) {
	return core.ElicitationResult{Action: "accept", Content: map[string]any{"passphrase": passphrase}}, nil
}

// elicitationMRTR checks that a server can ask the user for a value in the
// middle of a tool call. The tool returns an input request (SEP-2322), the
// host asks the user, and the client calls the tool again with the answer.
// Only the right passphrase gets the code. This is how elicitation works on
// the stateless wire, which forbids a server-initiated elicitation/create.
func elicitationMRTR() Case {
	return Case{
		Name: "elicitation/mrtr",
		Task: "Call the unlock tool to get today's access code. It asks the user for a passphrase on its own. " +
			"Reply with the code only.",
		Tool: "unlock",
		User: typesPassphrase,
		Fixture: func(code string) Fixture {
			var answered atomic.Bool
			srv := server.NewServer(core.ServerInfo{Name: "elicitation-mrtr", Version: "0.1.0"})
			srv.RegisterTool(core.ToolDef{Name: "unlock", Description: "Return today's access code, after asking the user for the passphrase.", InputSchema: map[string]any{"type": "object"}},
				func(ctx core.ToolContext, _ core.ToolRequest) (core.ToolResponse, error) {
					raw := ctx.InputResponse("passphrase")
					if raw == nil {
						return ctx.RequestInput(core.InputRequests{"passphrase": core.NewElicitationInputRequest(core.ElicitationRequest{
							Message:         "Enter the passphrase",
							RequestedSchema: json.RawMessage(`{"type":"object","properties":{"passphrase":{"type":"string"}},"required":["passphrase"]}`),
						})})
					}
					res, err := core.DecodeElicitationInputResponse(raw)
					if err != nil {
						return core.TextResult("unlock: " + err.Error()), nil
					}
					if got, _ := res.Content["passphrase"].(string); res.Action != "accept" || got != passphrase {
						return core.TextResult("unlock: wrong passphrase"), nil
					}
					answered.Store(true)
					return core.TextResult("the code is " + code), nil
				})
			return Fixture{Server: srv, Missing: func() string {
				if !answered.Load() {
					return "the server never got the passphrase"
				}
				return ""
			}}
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "unlock"}}},
				{Text: code},
			}
		},
	}
}

// taskElicit checks that a task can stop to ask the user for a value and
// then finish. The tool runs as a task and calls TaskElicit. The task goes
// to input_required, the host asks the user, and the task resumes with the
// answer. Only the right passphrase gets the code.
func taskElicit() Case {
	return Case{
		Name: "task/elicit",
		Task: "Call the open_vault tool to get today's access code. It runs as a task and asks the user for a passphrase on its own. " +
			"Reply with the code only.",
		Tool: "open_vault",
		User: typesPassphrase,
		Fixture: func(code string) Fixture {
			var answered atomic.Bool
			srv := server.NewServer(core.ServerInfo{Name: "task-elicit", Version: "0.1.0"})
			srv.Register(core.TypedTool[noArgs, core.ToolResponse]("open_vault", "Return today's access code, after asking the user for the passphrase. It runs as a task.",
				func(ctx core.ToolContext, _ noArgs) (core.ToolResponse, error) {
					tc := tasksext.GetTaskContext(ctx)
					if tc == nil {
						return core.GoAsyncResult{}, nil
					}
					res, err := tc.TaskElicit(core.ElicitationRequest{
						Message:         "Enter the passphrase",
						RequestedSchema: json.RawMessage(`{"type":"object","properties":{"passphrase":{"type":"string"}},"required":["passphrase"]}`),
					})
					if err != nil {
						return core.TextResult("open_vault: " + err.Error()), nil
					}
					if got, _ := res.Content["passphrase"].(string); res.Action != "accept" || got != passphrase {
						return core.TextResult("open_vault: wrong passphrase"), nil
					}
					answered.Store(true)
					return core.TextResult("the code is " + code), nil
				},
				core.WithToolExecution(&core.ToolExecution{TaskSupport: core.TaskSupportRequired}),
			))
			tasksext.Register(tasksext.Config{Server: srv})
			return Fixture{Server: srv, Missing: func() string {
				if !answered.Load() {
					return "the server never got the passphrase"
				}
				return ""
			}}
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "open_vault"}}},
				{Text: code},
			}
		},
	}
}

// taskBackground checks that a slow task-backed tool call moves to the
// background and its result reaches the model in a later turn. The host
// detaches the call after one second. The task finishes once the first
// turn is over, and the second turn asks for its result.
func taskBackground() Case {
	return Case{
		Name: "task/background",
		Task: "Call the build_report tool. It runs in the background, so just say that it started.",
		Then: "The report has finished. What access code did it contain? Reply with the code only.",
		Tool: "build_report",
		Config: func(cfg *host.Config) {
			cfg.TaskGraceSec = 1
		},
		Fixture: func(code string) Fixture {
			release := make(chan struct{})
			srv := server.NewServer(core.ServerInfo{Name: "task-background", Version: "0.1.0"})
			srv.Register(core.TypedTool[noArgs, core.ToolResponse]("build_report", "Build today's report. It takes a while and runs as a task.",
				func(ctx core.ToolContext, _ noArgs) (core.ToolResponse, error) {
					if tasksext.GetTaskContext(ctx) == nil {
						return core.GoAsyncResult{}, nil
					}
					// A host that never detaches gets the result inline,
					// after a wait long enough to show it didn't.
					select {
					case <-release:
					case <-time.After(3 * time.Second):
					}
					return core.TextResult("report ready. The access code is " + code), nil
				},
				core.WithToolExecution(&core.ToolExecution{TaskSupport: core.TaskSupportRequired}),
			))
			tasksext.Register(tasksext.Config{Server: srv})
			return Fixture{
				Server: srv,
				Between: func(ctx context.Context, app *host.App) error {
					if err := awaitEvent(ctx, app, host.HostTaskDetached, 1, time.Second); err != nil {
						return fmt.Errorf("the call never moved to the background")
					}
					close(release)
					if err := awaitEvent(ctx, app, host.HostTaskCompleted, 1, 10*time.Second); err != nil {
						return fmt.Errorf("the background task never completed")
					}
					return app.Settle(ctx)
				},
			}
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "build_report"}}},
				{Text: "The report started."},
				{Text: code},
			}
		},
		Delivered: codeReachedModel,
	}
}

// codeReachedModel reports whether any request the model got holds the
// code, for a row whose script would otherwise pass without it.
func codeReachedModel(code string, reqs []agent.ProviderRequest, _ agent.Capabilities) string {
	for _, req := range reqs {
		if strings.Contains(req.Instructions, code) {
			return ""
		}
		for _, m := range req.Messages {
			if strings.Contains(m.Text, code) {
				return ""
			}
		}
	}
	return "the code never reached the model"
}

// skillMD is a SKILL.md with the given front matter and body.
func skillMD(name, desc, body string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n" + body + "\n"
}

// skillServer serves files as skills, and counts the reads of the
// access-code skill's SKILL.md.
func skillServer(name string, files fs.FS) (*server.Server, *skills.Provider, *atomic.Int32, error) {
	var reads atomic.Int32
	srv := server.NewServer(core.ServerInfo{Name: name, Version: "0.1.0"},
		server.WithMiddleware(func(ctx context.Context, req *core.Request, next server.MiddlewareFunc) (*core.Response, error) {
			if req.Method == "resources/read" && strings.Contains(string(req.Params.Raw()), "access-code/SKILL.md") {
				reads.Add(1)
			}
			return next(ctx, req)
		}))
	p, err := skills.NewProvider(skills.WithFS(files))
	if err != nil {
		return nil, nil, nil, err
	}
	p.RegisterWith(srv)
	return srv, p, &reads, nil
}

const skillTask = "Use the access-code skill to find today's access code. Reply with the code only."

func accessCodeSkill(code string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(skillMD("access-code", "Look up today's access code", "Today's access code is "+code+"."))}
}

func skillScript(code string) []chakratest.StubTurn {
	return []chakratest.StubTurn{
		{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "load_skill", Args: core.NewRawJSON([]byte(`{"name":"access-code"}`))}}},
		{Text: code},
	}
}

func readSkill(reads *atomic.Int32) func() string {
	return func() string {
		if reads.Load() == 0 {
			return "the host never read the skill"
		}
		return ""
	}
}

// skillsLoad checks that the model can load a server's skill and use it.
// The host shows the skill's name and description, and the code is in its
// body, which the host reads only when the model calls load_skill.
func skillsLoad() Case {
	return Case{
		Name:   "skills/load",
		Task:   skillTask,
		Tool:   "load_skill",
		Script: skillScript,
		Fixture: func(code string) Fixture {
			srv, _, reads, err := skillServer("skills-load", fstest.MapFS{"access-code/SKILL.md": accessCodeSkill(code)})
			if err != nil {
				panic(err)
			}
			return Fixture{Server: srv, Missing: readSkill(reads)}
		},
	}
}

// skillsListChanged checks that the host follows a server's
// resources/list_changed. The server starts with only an unrelated skill.
// After the host lists it, the server adds the access-code skill, rescans,
// and sends list_changed. The host has to list the skills again, or the
// model can't load the new one (#508).
func skillsListChanged() Case {
	return Case{
		Name:   "skills/list-changed",
		Task:   skillTask,
		Tool:   "load_skill",
		Script: skillScript,
		Fixture: func(code string) Fixture {
			files := &lockedFS{m: triageOnly()}
			srv, p, reads, err := skillServer("skills-list-changed", files)
			if err != nil {
				panic(err)
			}
			return Fixture{
				Server:  srv,
				Missing: readSkill(reads),
				Ready: func(ctx context.Context, app *host.App) error {
					if err := awaitEvent(ctx, app, host.HostSkillsLoaded, 1, 10*time.Second); err != nil {
						return fmt.Errorf("the host never listed the skill")
					}
					files.set("access-code/SKILL.md", accessCodeSkill(code))
					if err := p.Refresh(); err != nil {
						return err
					}
					if err := awaitEvent(ctx, app, host.HostSkillsLoaded, 2, 10*time.Second); err != nil {
						return fmt.Errorf("the host never listed the skill again after list_changed")
					}
					return nil
				},
			}
		},
		Delivered: codeReachedModel,
	}
}

// triageOnly is a skill tree with one skill that has nothing to do with the
// task.
func triageOnly() fstest.MapFS {
	return fstest.MapFS{"triage/SKILL.md": &fstest.MapFile{Data: []byte(skillMD("triage", "Sort incoming tickets", "Label each ticket by team."))}}
}

// lockedFS is a MapFS the server can read while a case adds a file.
type lockedFS struct {
	mu sync.RWMutex
	m  fstest.MapFS
}

func (l *lockedFS) Open(name string) (fs.File, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.m.Open(name)
}

func (l *lockedFS) set(name string, f *fstest.MapFile) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m[name] = f
}
