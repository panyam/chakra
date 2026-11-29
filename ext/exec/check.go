package exec

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// CheckSpec is a command that runs after a file write, such as go vet ./...
// after a .go file changes, or tsc --noEmit after a .ts one. Its result joins
// the write's own result, so the model reads what the edit broke at the edit
// that broke it, rather than at the next test run.
//
// Like CommandSpec, it comes from configuration. The model never names a
// check, and it can't call one as a tool.
type CheckSpec struct {
	// Name labels the check's output. It must match [a-z][a-z0-9_]*.
	Name string

	// Argv is the command and all its arguments. It is resolved on PATH once,
	// at construction, and never passed to a shell.
	//
	// An argument may name the written file, so a check covers only what
	// changed. {file} becomes the file's path and {dir} its directory, both
	// relative to Dir and starting with "./", such as "./money/money.go" and
	// "./money". With either one the check runs once for each different
	// expansion. go vet {dir} checks only the edited package, so it misses a
	// caller another package has. go vet ./... sees that caller, and checks
	// the whole module.
	Argv []string

	// Dir is the working directory, relative to the first root or absolute
	// inside one of them. Empty means the first root.
	Dir string

	// Extensions are the file suffixes that trigger the check, with the dot
	// (".go"). Empty means any write triggers it.
	Extensions []string

	// Timeout overrides Config.Timeout for this check.
	Timeout time.Duration
}

// The placeholders a CheckSpec argument may hold.
const (
	fileArg = "{file}"
	dirArg  = "{dir}"
)

// WriteSpec names a tool whose calls write files, and how to read the paths
// a call writes from its arguments. lsp.WriteSpec has the same shape, and
// files.Extension.WritePaths fits Paths for every files tool.
type WriteSpec struct {
	// Tool is the tool name, as the model calls it.
	Tool string

	// Paths returns the files the call writes, given its arguments.
	Paths func(args map[string]any) []string
}

// check is one resolved CheckSpec.
type check struct {
	cmd  *command
	exts []string
}

// matches reports whether a written path triggers the check.
func (c check) matches(p string) bool {
	if len(c.exts) == 0 {
		return true
	}
	for _, ext := range c.exts {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

// argvs is each command line the check runs for these written paths: one
// with no placeholder, or one per different expansion. A path outside the
// check's directory expands to nothing.
func (c check) argvs(paths []string) [][]string {
	var matched []string
	for _, p := range paths {
		if c.matches(p) {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		return nil
	}
	if !slicesHasPlaceholder(c.cmd.spec.Argv) {
		return [][]string{c.cmd.spec.Argv}
	}
	var out [][]string
	seen := map[string]bool{}
	for _, p := range matched {
		rel, err := filepath.Rel(c.cmd.dir, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		file := "./" + filepath.ToSlash(rel)
		dir := "./" + filepath.ToSlash(filepath.Dir(rel))
		argv := make([]string, len(c.cmd.spec.Argv))
		for i, a := range c.cmd.spec.Argv {
			argv[i] = strings.NewReplacer(fileArg, file, dirArg, dir).Replace(a)
		}
		if key := strings.Join(argv, "\x00"); !seen[key] {
			seen[key] = true
			out = append(out, argv)
		}
	}
	return out
}

func slicesHasPlaceholder(argv []string) bool {
	for _, a := range argv {
		if strings.Contains(a, fileArg) || strings.Contains(a, dirArg) {
			return true
		}
	}
	return false
}

// checkRun is one finished run of a check, kept as the baseline the next
// run of the same command line compares against.
type checkRun struct {
	exit  int
	lines []string
}

// checkState holds what each command line reported last time, so a write's
// result names only the problems that write added.
type checkState struct {
	mu   sync.Mutex
	last map[string]checkRun
}

func (s *Source) resolveChecks(cfg Config, timeout time.Duration) error {
	if len(cfg.Checks) > 0 && len(cfg.Writes) == 0 {
		return fmt.Errorf("exec: Config.Checks needs Config.Writes to say which tools write files")
	}
	s.checkState = &checkState{last: map[string]checkRun{}}
	s.writes = make(map[string]WriteSpec, len(cfg.Writes))
	for _, w := range cfg.Writes {
		if w.Tool == "" || w.Paths == nil {
			return fmt.Errorf("exec: WriteSpec needs both Tool and Paths")
		}
		s.writes[w.Tool] = w
	}
	seen := map[string]bool{}
	for _, spec := range cfg.Checks {
		if seen[spec.Name] {
			return fmt.Errorf("exec: two checks named %q", spec.Name)
		}
		seen[spec.Name] = true
		if len(spec.Argv) > 0 && slicesHasPlaceholder(spec.Argv[:1]) {
			return fmt.Errorf("exec: check %q: Argv[0] can't hold {file} or {dir}", spec.Name)
		}
		c, err := s.resolveCommand(CommandSpec{Name: spec.Name, Argv: spec.Argv, Dir: spec.Dir, Description: "check", Timeout: spec.Timeout}, timeout)
		if err != nil {
			return fmt.Errorf("exec: check %q: %w", spec.Name, err)
		}
		c.tool = "check " + spec.Name
		s.checks = append(s.checks, check{cmd: c, exts: spec.Extensions})
	}
	return nil
}

// CheckAfterWrite returns the middleware that runs Config.Checks after a
// write. It is nil when no check is configured. Extension.Middleware returns
// it too, so a host gets it with the extension.
//
// A check runs only after a write succeeds, and only when one of the written
// paths has one of its Extensions. A refused or failed write wrote nothing,
// so it skips the checks.
//
// The result names only what the write added. Each command line keeps what
// it reported last time, and the first write runs it once before writing
// to find out. So a repo with 40 warnings already doesn't repeat all 40
// after every edit. Line and column numbers are left out of the comparison,
// since an edit above a warning moves it. A passing check adds one line, so
// the model knows it ran. Writes that trigger checks run one at a time, so
// each compares against the one before.
func (s *Source) CheckAfterWrite() agent.ToolMiddleware {
	if len(s.checks) == 0 {
		return nil
	}
	return func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
		spec, ok := s.writes[info.Call.Name]
		if !ok {
			return next(ctx, info)
		}
		args := map[string]any{}
		if info.Call.Args.Len() > 0 {
			if info.Call.Args.Bind(&args) != nil {
				return next(ctx, info)
			}
		}
		type planned struct {
			c    check
			argv []string
		}
		var plan []planned
		for _, c := range s.checks {
			for _, argv := range c.argvs(spec.Paths(args)) {
				plan = append(plan, planned{c, argv})
			}
		}
		if len(plan) == 0 {
			return next(ctx, info)
		}

		st := s.checkState
		st.mu.Lock()
		defer st.mu.Unlock()
		for _, p := range plan {
			key := strings.Join(p.argv, "\x00")
			if _, ok := st.last[key]; !ok {
				if run, ok := s.runCheck(ctx, p.c, p.argv); ok {
					st.last[key] = run
				}
			}
		}
		res, err := next(ctx, info)
		if err != nil || res == nil || res.IsError {
			return res, err
		}
		var blocks []string
		for _, p := range plan {
			key := strings.Join(p.argv, "\x00")
			name, line := strings.TrimPrefix(p.c.cmd.tool, "check "), strings.Join(p.argv, " ")
			run, ok := s.runCheck(ctx, p.c, p.argv)
			if !ok {
				blocks = append(blocks, fmt.Sprintf("Check %s (%s) timed out after %s, so this edit is unchecked.", name, line, p.c.cmd.timeout))
				continue
			}
			before, had := st.last[key]
			st.last[key] = run
			blocks = append(blocks, renderCheck(name, line, run, before, had))
		}
		out := *res
		out.Content = append(append([]core.Content{}, res.Content...), core.Content{Type: "text", Text: strings.Join(blocks, "\n")})
		return &out, nil
	}
}

// runCheck runs one command line of a check under the sandbox. It reports
// false when the run timed out.
func (s *Source) runCheck(ctx context.Context, c check, argv []string) (checkRun, bool) {
	sp := s.spawn(ctx, spawnSpec{path: c.cmd.path, argv: argv, dir: c.cmd.dir, timeout: c.cmd.timeout, tool: c.cmd.tool})
	if sp.timedOut {
		return checkRun{}, false
	}
	var lines []string
	for _, v := range []streamView{sp.stdout, sp.stderr} {
		for _, l := range strings.Split(strings.TrimRight(v.text, "\n"), "\n") {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, l)
			}
		}
	}
	if sp.exit < 0 && sp.result != nil {
		for _, ct := range sp.result.Content {
			lines = append(lines, ct.Text)
		}
	}
	return checkRun{exit: sp.exit, lines: lines}, true
}

// position is a :line or :line:col after a file name, left out when two runs
// are compared.
var position = regexp.MustCompile(`:\d+(:\d+)?`)

// renderCheck says what a check reported after a write, against what the
// same command line reported before it.
func renderCheck(name, line string, run, before checkRun, had bool) string {
	if run.exit == 0 {
		return fmt.Sprintf("Check %s (%s) passes after this edit.", name, line)
	}
	seen := map[string]int{}
	if had && before.exit != 0 {
		for _, l := range before.lines {
			seen[position.ReplaceAllString(l, "")]++
		}
	}
	var added []string
	for _, l := range run.lines {
		k := position.ReplaceAllString(l, "")
		if seen[k] > 0 {
			seen[k]--
			continue
		}
		added = append(added, l)
	}
	kept := len(run.lines) - len(added)
	if len(added) == 0 {
		return fmt.Sprintf("Check %s (%s) still fails, exit %d, and this edit added nothing to it. Lines it reported before that still stand: %d.", name, line, run.exit, kept)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Check %s (%s) fails after this edit, exit %d. New since the last check:", name, line, run.exit)
	for _, l := range added {
		b.WriteString("\n" + l)
	}
	if kept > 0 {
		fmt.Fprintf(&b, "\nLines it reported before that still stand: %d.", kept)
	}
	return b.String()
}
