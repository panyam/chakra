package exec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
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
	// expansion. It skips a file the write deleted or moved away, and a
	// directory the write left with no matching file. go vet {dir} checks only the edited package, so it misses a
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
		// c.cmd.dir has its symlinks resolved, and a WriteSpec's path may not.
		// The file's own name is kept, even when it is a link.
		rel, err := filepath.Rel(c.cmd.dir, filepath.Join(resolveExisting(filepath.Dir(p)), filepath.Base(p)))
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
	return hasArg(argv, fileArg) || hasArg(argv, dirArg)
}

func hasArg(argv []string, placeholder string) bool {
	return slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, placeholder) })
}

// argvsAfter is argvs once the write is done. A delete or a move leaves paths
// that no longer exist, and gofmt -l {file} would report the missing file as a
// problem the edit caused. So {file} skips a missing file, and {dir} skips a
// directory with no file left that the check matches. A command line with no
// placeholder always runs, since a delete can break the rest of the module.
func (c check) argvsAfter(paths []string) [][]string {
	if !slicesHasPlaceholder(c.cmd.spec.Argv) {
		return c.argvs(paths)
	}
	var left []string
	for _, p := range paths {
		if hasArg(c.cmd.spec.Argv, fileArg) {
			if _, err := os.Stat(p); err != nil {
				continue
			}
		} else if !c.matchesIn(filepath.Dir(p)) {
			continue
		}
		left = append(left, p)
	}
	return c.argvs(left)
}

// matchesIn reports whether dir directly holds a file that matches.
func (c check) matchesIn(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool { return !e.IsDir() && c.matches(e.Name()) })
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
	if len(cfg.Checks)+len(cfg.Formatters) > 0 && len(cfg.Writes) == 0 {
		return fmt.Errorf("exec: Config.Checks and Config.Formatters need Config.Writes to say which tools write files")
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
	for _, spec := range cfg.Formatters {
		if seen[spec.Name] {
			return fmt.Errorf("exec: two checks or formatters named %q", spec.Name)
		}
		seen[spec.Name] = true
		if len(spec.Argv) > 0 && slicesHasPlaceholder(spec.Argv[:1]) {
			return fmt.Errorf("exec: formatter %q: Argv[0] can't hold {file} or {dir}", spec.Name)
		}
		c, err := s.resolveCommand(CommandSpec{Name: spec.Name, Argv: spec.Argv, Dir: spec.Dir, Description: "formatter", Timeout: spec.Timeout}, timeout)
		if err != nil {
			return fmt.Errorf("exec: formatter %q: %w", spec.Name, err)
		}
		c.tool = "format " + spec.Name
		s.formatters = append(s.formatters, check{cmd: c, exts: spec.Extensions})
	}
	return nil
}

// CheckAfterWrite returns the middleware that runs Config.Checks after a
// write. It is nil when no check is configured. Extension.Middleware returns
// it too, so a host gets it with the extension.
//
// A check runs only after a write succeeds, and only when one of the written
// paths has one of its Extensions. A refused or failed write wrote nothing,
// so it skips the checks. A check the model switched off (Config.CheckSwitch)
// doesn't run.
//
// When one model call sends several writes, they run in parallel, and the
// checks run once, after the step's last write, over every path the step
// wrote (#411). That write's result carries the report, and the others say
// so. A write waits at most checkGrace for the rest of its step. Past that,
// say while a sibling waits for a user's approval, it runs the checks on
// what has been written so far, and a later sibling runs them again.
//
// The result names only what the step added. Each command line keeps what
// it reported last time, and the first write runs it once before writing
// to find out. So a repo with 40 warnings already doesn't repeat all 40
// after every edit. Line and column numbers are left out of the comparison,
// since an edit above a warning moves it. A passing check adds one line, so
// the model knows it ran.
func (s *Source) CheckAfterWrite() agent.ToolMiddleware {
	if len(s.checks) == 0 && len(s.formatters) == 0 {
		return nil
	}
	return func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
		paths, ok := s.writtenPaths(info.Call)
		if !ok {
			return next(ctx, info)
		}
		if len(s.plan(paths)) == 0 {
			res, err := next(ctx, info)
			return s.format(ctx, paths, res, err)
		}
		// The step's writes that trigger a check, this one included.
		var writers []string
		var all []string
		for _, c := range info.StepCalls {
			if p, ok := s.writtenPaths(c); ok && len(s.plan(p)) > 0 {
				writers = append(writers, c.ID)
				all = append(all, p...)
			}
		}
		if len(writers) < 2 {
			writers, all = []string{info.Call.ID}, paths
		}
		s.baseline(ctx, s.plan(all))
		res, err := next(ctx, info)
		res, err = s.format(ctx, paths, res, err)
		wrote := err == nil && res != nil && !res.IsError
		g := s.checkGroups.join(info.Step, writers)
		last := g.finish(info.Call.ID, paths, wrote)
		if !last && !g.wait(ctx, checkGrace) {
			// The rest of the step is late. Check what is written so far,
			// and let the group go, since a write that never came would
			// keep it in the map.
			s.checkGroups.drop(g)
			last = true
		}
		if !last {
			if !wrote {
				return res, err
			}
			return withText(res, fmt.Sprintf("The checks run once for this step's %d writes, after the last one. Its result has their report.", len(writers))), nil
		}
		// The last write runs the checks even when it failed itself, since
		// its siblings' results point here.
		report := s.runChecks(ctx, g.take())
		if report == "" || res == nil {
			return res, err
		}
		return withText(res, report), err
	}
}

// checkGrace is how long a write waits for the rest of its step's writes
// before it runs the checks itself. A test shortens it.
var checkGrace = 10 * time.Second

// writtenPaths is the files call writes, and false when it isn't a write
// tool or its arguments don't parse.
func (s *Source) writtenPaths(call agent.ToolCall) ([]string, bool) {
	spec, ok := s.writes[call.Name]
	if !ok {
		return nil, false
	}
	args := map[string]any{}
	if call.Args.Len() > 0 {
		if call.Args.Bind(&args) != nil {
			return nil, false
		}
	}
	return spec.Paths(args), true
}

// planned is one command line a write triggers.
type planned struct {
	c    check
	argv []string
}

// plan is each command line the switched-on checks run for paths.
func (s *Source) plan(paths []string) []planned {
	return s.planWith(paths, check.argvs)
}

func (s *Source) planWith(paths []string, argvs func(check, []string) [][]string) []planned {
	var out []planned
	for _, c := range s.checks {
		if !s.checkOn(c) {
			continue
		}
		for _, argv := range argvs(c, paths) {
			out = append(out, planned{c, argv})
		}
	}
	return out
}

// baseline runs each command line in plan that has never run, so the first
// report after it can say what the write added.
func (s *Source) baseline(ctx context.Context, plan []planned) {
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
}

// runChecks runs the checks paths trigger and renders what each reported
// against its last run. It is "" when paths trigger none. When a delete left
// every check nothing to run on, it says so, since the step's other writes may
// point here for the report.
func (s *Source) runChecks(ctx context.Context, paths []string) string {
	before := s.plan(paths)
	if len(before) == 0 {
		return ""
	}
	plan := s.planWith(paths, check.argvsAfter)
	st := s.checkState
	st.mu.Lock()
	defer st.mu.Unlock()
	// A command line with nothing left to run on starts over if its file
	// comes back.
	for _, p := range before {
		if !slices.ContainsFunc(plan, func(q planned) bool { return slices.Equal(p.argv, q.argv) }) {
			delete(st.last, strings.Join(p.argv, "\x00"))
		}
	}
	if len(plan) == 0 {
		return "No check ran, since this edit left no file for one to check."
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
	return strings.Join(blocks, "\n")
}

// withText is res with text added as one more content block.
func withText(res *core.ToolResult, text string) *core.ToolResult {
	out := *res
	out.Content = append(append([]core.Content{}, res.Content...), core.Content{Type: "text", Text: text})
	return &out
}

// checkGroups tracks each step's writes, so the checks run once after the
// last of them.
type checkGroups struct {
	mu     sync.Mutex
	groups map[string]*checkGroup
}

// checkGroup is one step's writes that trigger checks.
type checkGroup struct {
	mu      sync.Mutex
	key     string
	want    int
	joined  int
	done    int
	paths   []string
	settled chan struct{}
}

// join returns the group for these writers in step, made on first use. The
// writers' IDs name it, since a step's call IDs are unique.
func (gs *checkGroups) join(step int, writers []string) *checkGroup {
	key := fmt.Sprint(step) + "\x00" + strings.Join(writers, "\x00")
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.groups == nil {
		gs.groups = map[string]*checkGroup{}
	}
	g, ok := gs.groups[key]
	if !ok {
		g = &checkGroup{key: key, want: len(writers), settled: make(chan struct{})}
		gs.groups[key] = g
	}
	g.joined++
	if g.joined == g.want {
		// Every writer has its pointer, so the map can let it go.
		delete(gs.groups, key)
	}
	return g
}

// drop removes g from the map, if it is still there.
func (gs *checkGroups) drop(g *checkGroup) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.groups[g.key] == g {
		delete(gs.groups, g.key)
	}
}

// finish records one write, with its paths when it wrote, and reports
// whether it was the group's last.
func (g *checkGroup) finish(id string, paths []string, wrote bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if wrote {
		g.paths = append(g.paths, paths...)
	}
	g.done++
	if g.done == g.want {
		close(g.settled)
		return true
	}
	return false
}

// wait reports whether the group's last write finished within grace.
func (g *checkGroup) wait(ctx context.Context, grace time.Duration) bool {
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-g.settled:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	return false
}

// take returns the paths written since the last take, and clears them, so
// a write past its grace and the last write don't check the same paths
// twice for nothing.
func (g *checkGroup) take() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.paths
	g.paths = nil
	return p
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

// SetChecksTool is the tool Config.CheckSwitch offers.
const SetChecksTool = "set_checks"

// checkSwitch is which checks the model switched off.
type checkSwitch struct {
	offered bool
	mu      sync.Mutex
	off     map[string]bool
}

// checkOn reports whether c runs after a write.
func (s *Source) checkOn(c check) bool {
	s.checkSwitch.mu.Lock()
	defer s.checkSwitch.mu.Unlock()
	return !s.checkSwitch.off[checkName(c)]
}

func checkName(c check) string { return strings.TrimPrefix(c.cmd.tool, "check ") }

func (s *Source) setChecksDef() core.ToolDef {
	s.checkSwitch.offered = true
	var names, lines []string
	for _, c := range s.checks {
		names = append(names, checkName(c))
		lines = append(lines, checkName(c)+" ("+strings.Join(c.cmd.spec.Argv, " ")+")")
	}
	list := map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": names}}
	return core.ToolDef{
		Name:  SetChecksTool,
		Title: "Switch checks on or off",
		Description: "After each edit, these checks run and their report joins the edit's result: " + strings.Join(lines, ", ") + ". " +
			"Switch off a check whose report you don't need for now, and switch it back on when you do. A check stays off until you switch it on. " +
			"Call with neither list to see which are on.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"off": withDesc(list, "Checks to switch off."),
				"on":  withDesc(list, "Checks to switch back on."),
			},
		},
		Annotations: map[string]any{"destructiveHint": false, "idempotentHint": true},
	}
}

func withDesc(schema map[string]any, desc string) map[string]any {
	out := map[string]any{"description": desc}
	for k, v := range schema {
		out[k] = v
	}
	return out
}

// setChecks switches the named checks and says which are on. A name that
// isn't a check is refused, and nothing changes.
func (s *Source) setChecks(args map[string]any) *core.ToolResult {
	known := map[string]bool{}
	for _, c := range s.checks {
		known[checkName(c)] = true
	}
	read := func(key string) ([]string, error) {
		raw, _ := args[key].([]any)
		var out []string
		for _, v := range raw {
			n, _ := v.(string)
			if !known[n] {
				return nil, fmt.Errorf("no check named %q", n)
			}
			out = append(out, n)
		}
		return out, nil
	}
	off, err := read("off")
	if err != nil {
		return toolError(err.Error())
	}
	on, err := read("on")
	if err != nil {
		return toolError(err.Error())
	}
	sw := &s.checkSwitch
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.off == nil {
		sw.off = map[string]bool{}
	}
	for _, n := range off {
		sw.off[n] = true
	}
	for _, n := range on {
		delete(sw.off, n)
	}
	var onNow, offNow []string
	for _, c := range s.checks {
		if n := checkName(c); sw.off[n] {
			offNow = append(offNow, n)
		} else {
			onNow = append(onNow, n)
		}
	}
	text := "On: " + orNone(onNow) + ". Off: " + orNone(offNow) + "."
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: text}}}
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// format runs the formatters on the paths a successful write wrote, and adds
// a note to res for each file one rewrote or failed on. A failed write
// skips them.
func (s *Source) format(ctx context.Context, paths []string, res *core.ToolResult, err error) (*core.ToolResult, error) {
	if len(s.formatters) == 0 || err != nil || res == nil || res.IsError {
		return res, err
	}
	var notes []string
	for _, f := range s.formatters {
		for _, argv := range f.argvsAfter(paths) {
			before := fileSums(paths)
			run, ok := s.runCheck(ctx, f, argv)
			name, line := strings.TrimPrefix(f.cmd.tool, "format "), strings.Join(argv, " ")
			switch {
			case !ok:
				notes = append(notes, fmt.Sprintf("Formatter %s (%s) timed out after %s.", name, line, f.cmd.timeout))
			case run.exit != 0:
				notes = append(notes, fmt.Sprintf("Formatter %s (%s) failed, exit %d:\n%s", name, line, run.exit, strings.Join(run.lines, "\n")))
			default:
				for _, p := range changed(before, fileSums(paths)) {
					notes = append(notes, fmt.Sprintf("Formatter %s (%s) rewrote %s, so it no longer matches what you wrote. Read it again before you edit it.", name, line, p))
				}
			}
		}
	}
	if len(notes) == 0 {
		return res, nil
	}
	return withText(res, strings.Join(notes, "\n")), nil
}

// fileSums is each path's content hash, or "" for a file it can't read.
func fileSums(paths []string) map[string]string {
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			out[p] = ""
			continue
		}
		sum := sha256.Sum256(b)
		out[p] = hex.EncodeToString(sum[:])
	}
	return out
}

// changed is the paths whose hash differs between before and after, in
// order.
func changed(before, after map[string]string) []string {
	var out []string
	for p, h := range after {
		if before[p] != h {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}
