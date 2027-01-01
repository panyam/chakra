package surfaces

import (
	"context"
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
const CommandPasses = "command_passes"

// reportBytes caps how much of a failing command's output goes back to the
// model. Test output ends with what failed, so the end is kept.
const reportBytes = 4000

// commandPasses makes CommandPasses checks over src. A nil src has no
// commands.
func commandPasses(src *exec.Source, changed func(context.Context) (bool, error)) practice.Factory {
	return func(with core.RawJSON) (practice.Check, error) {
		var w struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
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
		if err := src.CheckCommand(w.Command, w.Args...); err != nil {
			return nil, fmt.Errorf("with.command: %w", err)
		}
		return practice.IfChanged(changed, func(ctx context.Context, _ agent.TurnEndInfo) (practice.Result, error) {
			run, err := src.RunCommand(ctx, w.Command, w.Args...)
			if err != nil {
				return practice.Result{}, err
			}
			out := lastLines(run.Output, reportBytes)
			switch run.Exit {
			case 0:
				return practice.Result{OK: true}, nil
			case 126, 127:
				// A shell exits with these when it can't run or can't find a
				// program, so the tests never started.
				return practice.Result{}, fmt.Errorf("%s exited %d: %s", w.Command, run.Exit, lastLines(out, 300))
			}
			return practice.Result{Report: fmt.Sprintf("%s exited %d:\n%s", w.Command, run.Exit, out)}, nil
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

// newPracticesExtension builds cfg.Practices. src runs their commands, gx is
// the workspace's git extension, and locks serves LockedFiles. Each can be nil,
// locks only when no practice has that kind.
func newPracticesExtension(cfg WorkspaceConfig, src *exec.Source, gx *git.Extension, locks *fileLocks) (*practicesExtension, error) {
	x := &practicesExtension{}
	if gx == nil {
		// An error here means there is no git to ask. changed then says so, and
		// the checks run on every answer.
		if w, err := git.New(git.Config{Roots: cfg.Roots, AllowNone: true}); err == nil {
			x.watch, gx = w, w
		}
	}
	changed := func(ctx context.Context) (bool, error) {
		if gx == nil {
			return false, errors.New("git isn't installed")
		}
		return gx.ChangedThisTurn(ctx)
	}
	kinds := practice.Kinds{CommandPasses: commandPasses(src, changed)}
	kinds[LockedFiles] = locks.factory
	maps.Copy(kinds, cfg.PracticeKinds)
	// Locked files go first. Otherwise the tests could pass because the turn
	// changed them, and the model would hear about that only afterwards.
	specs := slices.Clone(cfg.Practices)
	slices.SortStableFunc(specs, func(a, b practice.Spec) int {
		first := func(s practice.Spec) int {
			if s.Kind == LockedFiles {
				return 0
			}
			return 1
		}
		return first(a) - first(b)
	})
	ps, err := kinds.Build(specs)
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
