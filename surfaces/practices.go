package surfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/exec"
	"github.com/panyam/chakra/ext/git"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
	"github.com/panyam/mcpkit/core"
)

// CommandPasses is the practice kind that runs a command from exec.commands and
// wants exit status 0. It skips a turn that changed no files.
//
//	"with": {"command": "test", "args": ["./..."]}
//
// It can check only what the turn changed. {file} and {dir} in args mean what
// they do in exec.checks, and the command then runs once for each changed file
// or directory. extensions limits which files count. quiet also fails a
// command that prints anything, for one such as gofmt -l that exits 0 either
// way.
//
//	"with": {"command": "format_check", "args": ["{file}"], "extensions": [".go"], "quiet": true}
const CommandPasses = "command_passes"

// reportBytes caps how much of a failing command's output goes back to the
// model. Test output ends with what failed, so the end is kept.
const reportBytes = 4000

// turnFiles says what the turn changed.
type turnFiles interface {
	ChangedThisTurn(context.Context) (bool, error)
	ChangedFiles(context.Context) ([]string, error)
}

// noGit is turnFiles without git.
type noGit struct{}

func (noGit) ChangedThisTurn(context.Context) (bool, error) {
	return false, errors.New("git isn't installed")
}

func (noGit) ChangedFiles(context.Context) ([]string, error) {
	return nil, errors.New("git isn't installed")
}

// commandPasses makes CommandPasses checks over src. A nil src has no
// commands.
func commandPasses(src *exec.Source, turn turnFiles) practice.Factory {
	return func(with core.RawJSON) (practice.Check, error) {
		var w struct {
			Command    string   `json:"command"`
			Args       []string `json:"args"`
			Extensions []string `json:"extensions"`
			Quiet      bool     `json:"quiet"`
		}
		if err := practice.DecodeWith(with, &w); err != nil {
			return nil, err
		}
		if w.Command == "" {
			return nil, errors.New("with.command is required")
		}
		if src == nil {
			return nil, fmt.Errorf("with.command %q: the workspace file has no exec section", w.Command)
		}
		// A placeholder is checked as it would be filled in for some file.
		example := "./file"
		if len(w.Extensions) > 0 {
			example += w.Extensions[0]
		}
		filled := strings.NewReplacer("{file}", example, "{dir}", "./dir")
		args, each := make([]string, len(w.Args)), false
		for i, a := range w.Args {
			args[i] = filled.Replace(a)
			each = each || args[i] != a
		}
		if err := src.CheckCommand(w.Command, args...); err != nil {
			return nil, fmt.Errorf("with.command: %w", err)
		}
		// runOnce says why the command failed, and "" when it passed.
		runOnce := func(ctx context.Context, args []string) (string, error) {
			run, err := src.RunCommand(ctx, w.Command, args...)
			if err != nil {
				return "", err
			}
			line := strings.Join(append([]string{w.Command}, args...), " ")
			out := lastLines(run.Output, reportBytes)
			switch {
			case run.Exit == 126 || run.Exit == 127:
				// A shell exits with these when it can't run or can't find a
				// program, so the tests never started.
				return "", fmt.Errorf("%s exited %d: %s", line, run.Exit, lastLines(out, 300))
			case run.Exit != 0:
				return fmt.Sprintf("%s exited %d:\n%s", line, run.Exit, out), nil
			case w.Quiet && strings.TrimSpace(run.Output) != "":
				return fmt.Sprintf("%s printed:\n%s", line, out), nil
			}
			return "", nil
		}
		if each || len(w.Extensions) > 0 {
			return func(ctx context.Context, _ agent.TurnEndInfo) (practice.Result, error) {
				files, err := turn.ChangedFiles(ctx)
				if err != nil {
					return practice.Result{}, fmt.Errorf("can't tell which files changed: %w", err)
				}
				runs, err := src.ArgsFor(w.Command, w.Args, w.Extensions, files)
				if err != nil {
					return practice.Result{}, err
				}
				var failed []string
				size := 0
				for i, args := range runs {
					why, err := runOnce(ctx, args)
					if err != nil {
						return practice.Result{}, err
					}
					if why == "" {
						continue
					}
					failed = append(failed, why)
					if size += len(why); size >= reportBytes && i < len(runs)-1 {
						failed = append(failed, fmt.Sprintf("The other %d weren't run.", len(runs)-1-i))
						break
					}
				}
				return practice.Result{OK: len(failed) == 0, Report: strings.Join(failed, "\n")}, nil
			}, nil
		}
		return practice.IfChanged(turn.ChangedThisTurn, func(ctx context.Context, _ agent.TurnEndInfo) (practice.Result, error) {
			why, err := runOnce(ctx, w.Args)
			return practice.Result{OK: err == nil && why == "", Report: why}, err
		}), nil
	}
}

// lastLines is the end of s in whole lines, at most max bytes. A single line
// longer than that is cut.
func lastLines(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 {
		s = s[i+1:]
	}
	return "...\n" + strings.ToValidUTF8(s, "")
}

// practiceSets are named lists of practices, for WorkspaceConfig.PracticeSet.
// A practice here runs a command by the name a project gives it, since chakra
// doesn't know how a project tests or formats.
var practiceSets = map[string][]practice.Spec{
	"coding": {
		{Name: "tests-pass", Kind: CommandPasses, With: core.NewRawJSON([]byte(`{"command": "test"}`))},
		{Name: "format-clean", Kind: CommandPasses, With: core.NewRawJSON([]byte(`{"command": "format_check"}`))},
	},
}

// practices is c.Practices on top of the set. A practice in both is as
// c.Practices has it. One that only the set has is left out when the project
// has no command of that name, and a set that adds nothing is an error.
func (c WorkspaceConfig) practices() ([]practice.Spec, error) {
	if c.PracticeSet == "" {
		return c.Practices, nil
	}
	set, ok := practiceSets[c.PracticeSet]
	if !ok {
		return nil, fmt.Errorf("practiceSet %q: use one of %q", c.PracticeSet, slices.Sorted(maps.Keys(practiceSets)))
	}
	named := joinNamed(set, c.Practices, practiceName)
	var out []practice.Spec
	var missing []string
	for _, s := range named {
		if slices.ContainsFunc(c.Practices, func(own practice.Spec) bool { return own.Name == s.Name }) {
			out = append(out, s)
			continue
		}
		var with struct{ Command string }
		_ = json.Unmarshal(s.With.Raw(), &with)
		if c.Exec == nil || !slices.ContainsFunc(c.Exec.Commands, func(cmd exec.CommandSpec) bool { return cmd.Name == with.Command }) {
			missing = append(missing, with.Command)
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 && !c.ReadOnly {
		return nil, fmt.Errorf("practiceSet %q: exec.commands has none of %s", c.PracticeSet, strings.Join(missing, ", "))
	}
	return out, nil
}

func practiceName(s practice.Spec) string { return s.Name }

// practicesExtension runs the workspace's practices at turn end.
type practicesExtension struct {
	host.BaseExtension
	hooks []agent.TurnEndHook
	// prompt holds each practice's prompt line.
	prompt string
	// watch sees file changes for a workspace whose file doesn't turn on git.
	// It is nil when the git extension does that.
	watch *git.Extension
}

// newPracticesExtension builds cfg.Practices. src runs their commands and gx is
// the workspace's git extension, and either can be nil.
func newPracticesExtension(cfg WorkspaceConfig, src *exec.Source, gx *git.Extension) (*practicesExtension, error) {
	x := &practicesExtension{}
	if gx == nil {
		// An error here means there is no git to ask. changed then says so, and
		// the checks run on every answer.
		if w, err := git.New(git.Config{Roots: cfg.Roots, AllowNone: true}); err == nil {
			x.watch, gx = w, w
		}
	}
	var turn turnFiles = noGit{}
	if gx != nil {
		turn = gx
	}
	kinds := practice.Kinds{CommandPasses: commandPasses(src, turn)}
	maps.Copy(kinds, cfg.PracticeKinds)
	ps, err := kinds.Build(cfg.Practices)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, p := range ps {
		h, err := p.Hook()
		if err != nil {
			return nil, err
		}
		x.hooks = append(x.hooks, h)
		if p.Prompt != "" {
			lines = append(lines, p.Prompt)
		}
	}
	x.prompt = strings.Join(lines, "\n")
	return x, nil
}

func (x *practicesExtension) Name() string                      { return "practices" }
func (x *practicesExtension) TurnEndHooks() []agent.TurnEndHook { return x.hooks }

func (x *practicesExtension) PromptSections() []host.PromptSection {
	if x.prompt == "" {
		return nil
	}
	return []host.PromptSection{host.PromptSectionFunc(func(context.Context) string { return x.prompt })}
}

func (x *practicesExtension) TurnStart(ctx context.Context) error {
	if x.watch == nil {
		return nil
	}
	return x.watch.TurnStart(ctx)
}

// Middleware looks for repositories made during the turn, as ext/git's does.
func (x *practicesExtension) Middleware() []agent.ToolMiddleware {
	if x.watch == nil {
		return nil
	}
	return x.watch.Middleware()
}

// AddRoot watches a folder that joins mid-session.
func (x *practicesExtension) AddRoot(dir string) error {
	if x.watch == nil {
		return nil
	}
	return x.watch.AddRoot(dir)
}

// RemoveRoot undoes AddRoot.
func (x *practicesExtension) RemoveRoot(dir string) error {
	if x.watch == nil {
		return nil
	}
	return x.watch.RemoveRoot(dir)
}
