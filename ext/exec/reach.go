package exec

import (
	"context"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// Reach reports the paths outside the workspace that a command names, and
// says when it can't tell what a command opens. It implements
// host.ReachReporter for shell, exec_command and write_stdin.
//
// It reads the command and never runs it. Say the command is
// "cat ~/.zshrc | head": it reports ~/.zshrc. For python3 -c "..." it
// reports that it can't tell. It doesn't report a path inside the workspace.
//
// A program can open a file its command line doesn't show. "go test ./..." or
// a script in the workspace can read ~/.zshrc, and Reach reports nothing. Only
// Config.DenyRead stops such a read. So a policy built on this report covers
// what a command says, and the sandbox covers what it does.
//
// The run_* tools report nothing. The operator wrote those commands.
func (e *Extension) Reach(_ context.Context, info agent.ToolCallInfo) []agent.Reach {
	s := e.src
	if s.shell == nil {
		return nil
	}
	switch info.Call.Name {
	case ShellTool:
		a, err := parseShellArgs(info.Call.Args.Raw(), s.sandboxed())
		if err != nil {
			return nil
		}
		return s.reachOf(a.Command, a.Workdir)
	case ExecCommandTool:
		var a execCommandArgs
		if s.procs == nil || json.Unmarshal(info.Call.Args.Raw(), &a) != nil || a.Cmd == "" {
			return nil
		}
		return s.reachOf(shellArgv(a.Cmd), a.Workdir)
	case WriteStdinTool:
		var a writeStdinArgs
		if s.procs == nil || json.Unmarshal(info.Call.Args.Raw(), &a) != nil || strings.TrimSpace(a.Chars) == "" {
			return nil
		}
		return []agent.Reach{{Where: agent.ReachUnknown, Note: "it types into a running program"}}
	}
	return nil
}

func (s *Source) reachOf(argv []string, workdir string) []agent.Reach {
	roots := s.rootList()
	f := &reachFinder{roots: roots, dir: roots[0]}
	if workdir != "" {
		f.dir = resolveIn(roots[0], workdir)
	}
	f.command(argv, 0)
	return f.found
}

var _ host.ReachReporter = (*Extension)(nil)

// reachFinder collects what one tool call reaches. dir is where the current
// command runs, and cd moves it.
type reachFinder struct {
	roots []string
	dir   string
	// readOnly is whether the current command only reads the paths it names.
	readOnly bool
	found    []agent.Reach
}

func (f *reachFinder) add(r agent.Reach) {
	if !slices.Contains(f.found, r) {
		f.found = append(f.found, r)
	}
}

func (f *reachFinder) unknown(note string) {
	f.add(agent.Reach{Where: agent.ReachUnknown, Note: note})
}

// maxNesting bounds sh -c inside sh -c.
const maxNesting = 8

// wrappers run the command that follows them. Each entry lists the flags that
// take a value of their own.
var wrappers = map[string]string{
	"command": "", "env": "uC", "exec": "a", "nice": "n", "nohup": "", "stdbuf": "ioe", "sudo": "ugpCDhT", "time": "fo", "timeout": "sk",
}

// interpreters run code from an argument or from their input. Each entry lists
// the flags that take code. A cluster such as -lc or -ne counts by its last
// letter.
var interpreters = map[string]string{
	"python": "c", "node": "ep", "nodejs": "ep", "deno": "", "bun": "ep", "perl": "eE", "ruby": "e", "php": "r", "lua": "e", "osascript": "e", "Rscript": "e",
}

// valueFlags are an interpreter's flags whose value is the next argument, so
// that value isn't taken for the script's file.
var valueFlags = map[string][]string{
	"python": {"-W", "-X"}, "ruby": {"-r", "-I"}, "php": {"-d", "-c"}, "lua": {"-l"}, "osascript": {"-l"},
	"node": {"-r", "--require", "--import", "--loader", "-C", "--conditions"}, "nodejs": {"-r", "--require"}, "bun": {"-r", "--preload"},
}

// interpreter returns the flags that take code for a program such as
// python3.12, and whether it is an interpreter at all.
func interpreter(name string) (flags string, ok bool) {
	flags, ok = interpreters[family(name)]
	return flags, ok
}

func family(name string) string { return strings.TrimRight(name, "0123456789.") }

// command looks at one argv.
func (f *reachFinder) command(argv []string, depth int) {
	argv = f.unwrap(argv)
	if len(argv) == 0 {
		return
	}
	name := filepath.Base(argv[0])
	f.program(argv[0])
	args := argv[1:]
	f.readOnly = onlyReads(argv[0], args)
	defer func() { f.readOnly = false }()

	if shells[name] {
		if script, ok := shellScript(args); ok {
			if depth >= maxNesting {
				f.unknown("a shell inside too many others")
				return
			}
			f.script(script, depth+1)
			return
		}
	}
	if flags, ok := interpreter(name); ok || shells[name] {
		if note, _ := inlineCode(name, flags, args); note != "" {
			f.unknown(note)
		}
	} else {
		f.embedded(args, depth)
	}
	switch name {
	case "eval":
		if depth >= maxNesting {
			f.unknown("a shell inside too many others")
			return
		}
		f.script(strings.Join(args, " "), depth+1)
		return
	case "xargs", "parallel":
		f.unknown(name + " takes its arguments from its input")
	}
	for _, a := range args {
		f.word(a, name)
	}
	if name == "cd" || name == "pushd" {
		f.chdir(args)
	}
}

// readers only read the paths they are given. find and sed do too, without
// the flags onlyReads looks for.
var readers = map[string]bool{
	"cat": true, "cmp": true, "diff": true, "du": true, "egrep": true, "fgrep": true, "find": true, "grep": true,
	"head": true, "ls": true, "rg": true, "sed": true, "stat": true, "tail": true, "wc": true,
}

// onlyReads reports whether a command only reads the paths in its arguments.
// A program named by its path, as in ./cat, could be anything.
func onlyReads(name string, args []string) bool {
	if !readers[name] {
		return false
	}
	for i, a := range args {
		switch name {
		case "find":
			for _, flag := range []string{"-delete", "-exec", "-ok", "-fprint", "-fls"} {
				if strings.HasPrefix(a, flag) {
					return false
				}
			}
		case "sed":
			// Only sed -n with a range to print, such as 1,40p. A script
			// can also write a file.
			if i == 0 && a != "-n" || i == 1 && strings.Trim(a, "0123456789,$p") != "" || i > 1 && strings.HasPrefix(a, "-") {
				return false
			}
		case "rg":
			// --pre runs a program on each file.
			if strings.HasPrefix(a, "--pre") {
				return false
			}
		}
	}
	return true
}

// embedded looks for a shell or an interpreter with code among another
// program's arguments, as in find . -exec sh -c "..." or xargs python3 -c.
func (f *reachFinder) embedded(args []string, depth int) {
	for i, a := range args {
		name := filepath.Base(a)
		if script, ok := shellScript(args[i+1:]); ok && shells[name] {
			if depth >= maxNesting {
				f.unknown("a shell inside too many others")
				return
			}
			f.script(script, depth+1)
			return
		}
		if flags, ok := interpreter(name); ok {
			if note, passed := inlineCode(name, flags, args[i+1:]); passed {
				f.unknown(note)
				return
			}
		}
	}
}

// unwrap drops variable assignments and wrapper commands from the front, and
// looks at the paths in them.
func (f *reachFinder) unwrap(argv []string) []string {
	wrapper := ""
	for len(argv) > 0 {
		w := argv[0]
		_, isWrapper := wrappers[filepath.Base(w)]
		switch {
		case isAssignment(w):
			_, v, _ := strings.Cut(w, "=")
			f.word(v, "set")
		case isWrapper:
			wrapper = filepath.Base(w)
		case wrapper != "" && len(w) > 1 && w[0] == '-':
			f.word(w, wrapper)
			if len(w) == 2 && strings.IndexByte(wrappers[wrapper], w[1]) >= 0 && len(argv) > 1 {
				argv = argv[1:]
				f.word(argv[0], wrapper)
			}
		case wrapper == "timeout" && w != "" && w[0] >= '0' && w[0] <= '9':
			// How long, as in timeout 30.
		default:
			return argv
		}
		argv = argv[1:]
	}
	return nil
}

func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	})
}

// shellScript returns the script in a shell's arguments, as in -c or -lc.
func shellScript(args []string) (string, bool) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return "", false
		}
		if !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c") {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
	}
	return "", false
}

// inlineCode says that an interpreter runs code nobody here can read. passed
// is true when the code is in the arguments, and false when it comes from the
// interpreter's input. The note is "" when it runs a file or only prints its
// version.
func inlineCode(name, flags string, args []string) (note string, passed bool) {
	fromInput := "a script " + name + " reads from its input"
	fam := family(name)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-":
			return fromInput, false
		case fam == "deno" && a == "eval", a == "--eval", a == "--print", strings.HasPrefix(a, "--eval="), strings.HasPrefix(a, "--print="):
			return "a script passed to " + name, true
		case a == "--version", a == "--help", a == "-V", a == "-h":
			return "", false
		case !strings.HasPrefix(a, "-"):
			return "", false
		case strings.HasPrefix(a, "--"):
		case fam == "python" && strings.HasPrefix(a, "-m"):
			// python3 -m pytest runs a module, and the rest is its arguments.
			return "", false
		case flags != "" && (strings.IndexByte(flags, a[1]) >= 0 || strings.IndexByte(flags, a[len(a)-1]) >= 0):
			return "a script passed to " + name, true
		}
		if slices.Contains(valueFlags[fam], a) {
			i++
		}
	}
	return fromInput, false
}

// program looks at the command word. A program on PATH is the operator's
// choice. One named by a path elsewhere is a file the session wasn't given.
func (f *reachFinder) program(word string) {
	if !strings.Contains(word, "/") {
		return
	}
	path := resolveIn(f.dir, word)
	if found, err := osexec.LookPath(filepath.Base(word)); err == nil && found == path {
		return
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Dir(path) == filepath.Clean(dir) {
			return
		}
	}
	f.path(word, "run")
}

func (f *reachFinder) chdir(args []string) {
	for _, a := range args {
		if a == "-" {
			f.unknown("cd - goes back to an earlier folder")
			return
		}
		if !strings.HasPrefix(a, "-") {
			f.dir = resolveIn(f.dir, a)
			return
		}
	}
	f.dir = agent.ExpandHome("~")
	f.path("~", "cd")
}

// word looks for paths in one argument: the argument itself, a flag's value as
// in --file=/x and -I/x, and each part of /a:/b.
func (f *reachFinder) word(w, action string) {
	if strings.HasPrefix(w, "-") {
		if _, v, ok := strings.Cut(w, "="); ok {
			w = v
		} else if i := strings.IndexAny(w, "/~"); i > 0 {
			for i > 1 && w[i-1] == '.' {
				i--
			}
			w = w[i:]
		} else {
			return
		}
	} else if name, v, ok := strings.Cut(w, "="); ok && isAssignment(name+"=") {
		w = v
	}
	w = strings.TrimPrefix(w, "@")
	if rest, ok := strings.CutPrefix(w, "file://"); ok {
		w = rest
	} else if strings.Contains(w, "://") {
		return
	}
	for _, part := range strings.Split(w, ":") {
		if part != "" {
			f.path(part, action)
		}
	}
}

// harmless are the devices a command reads or writes without reaching
// anything.
var harmless = map[string]bool{
	"/dev/null": true, "/dev/zero": true, "/dev/random": true, "/dev/urandom": true, "/dev/tty": true,
	"/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true, "/dev/fd": true,
}

// path reports p when it is outside the roots. A word such as /foo/ in
// "sed -n /foo/p" looks like a path, so an absolute one counts only when its
// first directory exists.
func (f *reachFinder) path(p, action string) {
	if strings.HasPrefix(p, "~") && agent.ExpandHome(p) == p {
		f.unknown("another user's home directory")
		return
	}
	full := resolveIn(f.dir, p)
	if harmless[full] || filepath.Dir(full) == "/dev/fd" {
		return
	}
	if filepath.IsAbs(p) && full != "/" {
		first, _, _ := strings.Cut(full[1:], "/")
		if _, err := os.Lstat("/" + first); err != nil && !strings.ContainsAny(first, "*?[") {
			return
		}
	}
	if r := agent.PathReach(f.roots, full, action); r.Where == agent.ReachOutside {
		r.ReadOnly = f.readOnly
		f.add(r)
	}
	if strings.ContainsAny(full, "*?") {
		f.links(full, action)
	}
}

// maxWildcard bounds how many directory entries links reads.
const maxWildcard = 20000

// links reports where a pattern's links lead. Say notes in the workspace is a
// link to ~/notes. Then cat n* reads ~/notes, and the pattern alone doesn't
// show it. A quoted pattern goes through here too, since the word has lost
// its quotes, and at worst that reports a link the command doesn't follow.
func (f *reachFinder) links(pattern, action string) {
	segs := strings.Split(pattern[1:], "/")
	first := slices.IndexFunc(segs, func(s string) bool { return strings.ContainsAny(s, "*?") })
	// What lies below base is reported already, or is inside.
	base := "/" + filepath.Join(segs[:first]...)
	type found struct {
		path   string
		linked bool
	}
	at, left := []found{{path: base}}, maxWildcard
	for i := first; i < len(segs); i++ {
		var next []found
		for _, dir := range at {
			names := []string{segs[i]}
			if strings.ContainsAny(segs[i], "*?") {
				names = nil
				entries, _ := os.ReadDir(dir.path)
				if left -= len(entries); left < 0 {
					f.unknown("a wildcard over too many files")
					return
				}
				for _, e := range entries {
					if matchName(segs[i], e.Name()) {
						names = append(names, e.Name())
					}
				}
			}
			for _, name := range names {
				p := filepath.Join(dir.path, name)
				if st, err := os.Lstat(p); err == nil {
					next = append(next, found{p, dir.linked || st.Mode()&os.ModeSymlink != 0})
				}
			}
		}
		at = next
	}
	for _, m := range at {
		if !m.linked || agent.PathReach([]string{base}, m.path, action).Where == agent.ReachInside {
			continue
		}
		if r := agent.PathReach(f.roots, m.path, action); r.Where == agent.ReachOutside {
			r.ReadOnly = f.readOnly
			f.add(r)
		}
	}
}

// matchName matches one file name against a pattern of * and ?. Every other
// character is itself.
func matchName(pattern, name string) bool {
	ok, _ := filepath.Match(strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(pattern), name)
	return ok
}

// resolveIn is where p leads for a command that runs in dir.
func resolveIn(dir, p string) string {
	p = agent.ExpandHome(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}
