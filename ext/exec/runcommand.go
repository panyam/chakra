package exec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CommandRun is what a finished command reported.
type CommandRun struct {
	// Exit is the command's exit status.
	Exit int
	// Output is stdout and then stderr. Each is cut as Config.InlineOutput
	// says.
	Output string
	// Elapsed is how long the command ran.
	Elapsed time.Duration
}

// RunCommand runs the Config.Commands entry called name, as the operator wrote
// it, and waits for it. The caller is the host's own code, such as a practice
// that runs the tests before an answer is accepted. So the call passes no
// approval gate. It has the same sandbox, environment, timeout and argument
// rules as the model's run_<name> tool.
//
// An error means that the command gave no verdict. It is unknown, its
// arguments aren't permitted, it didn't start, it timed out or a signal ended
// it. A command that ran and exited with any status is a nil error.
func (s *Source) RunCommand(ctx context.Context, name string, args ...string) (CommandRun, error) {
	c, extra, err := s.commandFor(name, args)
	if err != nil {
		return CommandRun{}, err
	}
	started := time.Now()
	sp := s.spawn(ctx, spawnSpec{
		path:         c.path,
		argv:         append(append([]string{}, c.spec.Argv...), extra...),
		dir:          c.dir,
		timeout:      c.timeout,
		allowNetwork: c.spec.AllowNetwork,
		tool:         c.tool,
	})
	run := CommandRun{Exit: sp.exit, Elapsed: time.Since(started)}
	var parts []string
	for _, v := range []streamView{sp.stdout, sp.stderr} {
		if t := strings.TrimRight(v.text, "\n"); t != "" {
			parts = append(parts, t)
		}
	}
	run.Output = strings.Join(parts, "\n")
	if err := ctx.Err(); err != nil {
		return run, err
	}
	switch {
	case sp.timedOut:
		return run, fmt.Errorf("%s timed out after %s", name, c.timeout)
	case sp.exit < 0 && sp.result != nil && sp.result.IsError && len(sp.result.Content) > 0:
		return run, errors.New(sp.result.Content[0].Text)
	case sp.exit < 0:
		return run, fmt.Errorf("%s was ended by a signal", name)
	}
	return run, nil
}

// ArgsFor returns the argument lists to run the command called name with, for
// these changed files. Each goes to RunCommand. args may hold {file} and {dir},
// which mean what they do in CheckSpec.Argv, and then there is one list for
// each different expansion. A deleted file has none. Without a placeholder
// there is one list, args itself. extensions limits which files count, and
// when none of them does there is no list.
func (s *Source) ArgsFor(name string, args, extensions, files []string) ([][]string, error) {
	c, err := s.command(name)
	if err != nil {
		return nil, err
	}
	return check{cmd: &command{spec: CommandSpec{Argv: args}, dir: c.dir}, exts: extensions}.argvsAfter(files), nil
}

// CheckCommand reports whether RunCommand would accept name and args, without
// running anything. A caller that gets both from configuration calls it at
// startup, so a typo fails there.
func (s *Source) CheckCommand(name string, args ...string) error {
	_, _, err := s.commandFor(name, args)
	return err
}

func (s *Source) command(name string) (*command, error) {
	c, ok := s.cmds[toolPrefix+name]
	if !ok {
		var have []string
		for _, d := range s.defs {
			if n, ok := strings.CutPrefix(d.Name, toolPrefix); ok {
				have = append(have, n)
			}
		}
		if len(have) == 0 {
			return nil, fmt.Errorf("no command %q, since exec.commands is empty", name)
		}
		return nil, fmt.Errorf("no command %q in exec.commands (have %s)", name, strings.Join(have, ", "))
	}
	return c, nil
}

func (s *Source) commandFor(name string, args []string) (*command, []string, error) {
	c, err := s.command(name)
	if err != nil {
		return nil, nil, err
	}
	m := map[string]any{}
	if len(args) > 0 {
		list := make([]any, len(args))
		for i, a := range args {
			list[i] = a
		}
		m["args"] = list
	}
	extra, err := s.checkArgs(c, m)
	return c, extra, err
}
