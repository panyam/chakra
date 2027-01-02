package exec

import (
	osexec "os/exec"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
)

func words(s string) []string { return strings.Fields(s) }

func TestRulesLongestPrefixAndStrictestTie(t *testing.T) {
	rs, err := NewRules([]PrefixRule{
		{Prefix: [][]string{{"git"}}, Decision: Prompt},
		{Prefix: [][]string{{"git"}, {"status", "diff", "log"}}, Decision: Allow},
		{Prefix: [][]string{{"git"}, {"push"}, {"--force"}}, Decision: Forbidden},
		{Prefix: [][]string{{"go"}, {"test"}}, Decision: Allow},
		{Prefix: [][]string{{"go"}, {"test"}}, Decision: Prompt},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Decision{
		"git status -s":                Allow,
		"/usr/bin/git diff HEAD":       Allow,
		"git push":                     Prompt,
		"git push --force origin main": Forbidden,
		"go test ./...":                Prompt, // equal length: the stricter wins
		"gitx status":                  "",
		"go":                           "",
		"git statusx":                  Prompt,
	}
	for cmd, want := range cases {
		r, ok := rs.match(scriptCommand{argv: words(cmd), wild: -1})
		got := Decision("")
		if ok {
			got = r.Decision
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", cmd, got, want)
		}
	}
}

func TestRulesExamplesAreCheckedAtLoad(t *testing.T) {
	_, err := NewRules([]PrefixRule{{
		Prefix: [][]string{{"git"}, {"status"}}, Decision: Allow,
		Match: [][]string{words("git diff")},
	}})
	if err == nil || !strings.Contains(err.Error(), "does not match its example") {
		t.Errorf("a rule missing its own match example loaded: %v", err)
	}
	_, err = NewRules([]PrefixRule{{
		Prefix: [][]string{{"git"}}, Decision: Allow,
		NotMatch: [][]string{words("git push")},
	}})
	if err == nil || !strings.Contains(err.Error(), "notMatch") {
		t.Errorf("a rule matching its notMatch example loaded: %v", err)
	}
	for _, bad := range []PrefixRule{
		{Decision: Allow},
		{Prefix: [][]string{{"git"}, {}}, Decision: Allow},
		{Prefix: [][]string{{"git"}}, Decision: "maybe"},
	} {
		if _, err := NewRules([]PrefixRule{bad}); err == nil {
			t.Errorf("rule %+v loaded", bad)
		}
	}
}

func TestCommandsOfSplitsPlainScripts(t *testing.T) {
	cases := map[string][]string{
		"go test ./... && go vet ./...": {"go test ./...", "go vet ./..."},
		"git status; git diff":          {"git status", "git diff"},
		"go test ./... | tail -n 20":    {"go test ./...", "tail -n 20"},
		"make lint || true":             {"make lint", "true"},
		`grep -n 'a b' "file one.go"`:   {"grep -n a b file one.go"},
		"go test -run=TestX ./pkg":      {"go test -run=TestX ./pkg"},
		// Redirects that write nowhere drop out (#686).
		"ls docs 2>/dev/null | head -50":   {"ls docs", "head -50"},
		"go build ./... 2>&1 | tail":       {"go build ./...", "tail"},
		"go vet ./... >/dev/null 2>&1":     {"go vet ./..."},
		"git status > /dev/null; git diff": {"git status", "git diff"},
		"go test >> /dev/null":             {"go test"},
		"echo hi>/dev/null":                {"echo hi"},
		"go vet &>/dev/null && ls":         {"go vet", "ls"},
		"head -n 2 1>/dev/null":            {"head -n 2"},
	}
	for script, want := range cases {
		cmds, ok := commandsOf([]string{"bash", "-lc", script})
		if !ok {
			t.Errorf("%q: refused", script)
			continue
		}
		var got []string
		for _, c := range cmds {
			got = append(got, strings.Join(c.argv, " "))
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%q: got %q, want %q", script, got, want)
		}
	}
	// A quoted 'a b' must split as one word, not two.
	cmds, _ := commandsOf([]string{"sh", "-c", `grep 'a b' f`})
	if len(cmds[0].argv) != 3 {
		t.Errorf("quoted word split: %v", cmds[0].argv)
	}
}

// TestCommandsOfRefusesWhatItCannotRead lists the constructs that could hide
// a command from the rules. Each must make the splitter give up. The call is
// then treated as matching nothing, and it needs approval.
func TestCommandsOfRefusesWhatItCannotRead(t *testing.T) {
	for _, script := range []string{
		"echo $(rm -rf ~)",
		"echo $HOME",
		"rm $TARGET",
		"echo `rm -rf ~`",
		`echo "$HOME"`,
		"git status > /etc/passwd",
		"cat < /etc/shadow",
		"(rm -rf ~)",
		"{ rm -rf ~; }",
		// A wildcard whose matches differ by shell, or that can climb out.
		"ls .*",
		"ls .?/x",
		"ls ..*",
		"ls */../x",
		"ls **/*.go",
		"git pus[h]",
		"sleep 10 &",
		"FOO=bar rm -rf ~",
		`git status\
rm -rf ~`,
		"git status\nrm -rf ~",
		"echo 'unterminated",
		"git status;",
		"; git status",
		"git status && && ls",
		"echo hi # rm -rf ~",
		`echo "a\"b"`,
		// A ~ the shell may expand some other way.
		"rm -rf ~root",
		"ls ~+",
		`ls ~"/x"`,
		"git log --since=~/x",
		"ls a:~/x",
		// A backslash that changes what the shell reads.
		"grep \"a\\$b\" x",
		`grep "a\\" x`,
		"grep \"a\\\nb\" x",
		`grep a\|b x`,
		// Only /dev/null and 2>&1 count as writing nowhere.
		"go test 2>out.log",
		"go test > /dev/nullx",
		"go test >/dev/null/x",
		"go test 2>&3",
		"go test 1>&2",
		"echo hi2>&1",
		"go test >/tmp/x",
	} {
		if cmds, ok := commandsOf([]string{"bash", "-c", script}); ok {
			t.Errorf("%q: accepted as %v", script, cmds)
		}
	}
}

func TestCommandsOfLeavesOtherArgvAlone(t *testing.T) {
	for _, argv := range [][]string{
		{"bash", "script.sh"},
		{"bash", "-c", "ls", "extra"},
		{"python3", "-c", "print(1)"},
	} {
		cmds, ok := commandsOf(argv)
		if !ok || len(cmds) != 1 || strings.Join(cmds[0].argv, " ") != strings.Join(argv, " ") {
			t.Errorf("%q: got %v, %v; want it matched as one argv", argv, cmds, ok)
		}
	}
}

// TestSplitWordsMatchTheShell gives each script's arguments to a real sh and
// compares the words it gets with the words the rules judge.
func TestSplitWordsMatchTheShell(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for _, args := range []string{
		`-n "auto-ports\|AutoPorts" cmd/main.go`,
		`-nE "^func \(r \*Rules\)" rules.go`,
		`"a\|b"'c\|d'e`,
		`~/go/pkg/mod/x ~ "~/x" '~'`,
		`HEAD~3 a~ x"y"~z`,
	} {
		cmds, ok := commandsOf([]string{"sh", "-c", "show " + args})
		if !ok {
			t.Errorf("%s: refused", args)
			continue
		}
		out, err := osexec.Command("sh", "-c", `printf '%s\n' `+args).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(cmds[0].argv[1:], "\n") + "\n"; got != string(out) {
			t.Errorf("%s: read as %q, and sh reads %q", args, got, out)
		}
	}
}

// Home is a place like any other to a rule, so rm -rf ~ still asks.
func TestARuleStillAsksAboutHome(t *testing.T) {
	sh := &shell{rules: mustRules(t, []PrefixRule{
		{Prefix: [][]string{{"ls", "grep"}}, Decision: Allow},
		{Prefix: [][]string{{"rm"}, {"-rf"}}, Decision: Prompt},
	})}
	for script, want := range map[string]agent.CallDisposition{
		"ls ~/go/pkg/mod":             agent.DispositionReadOnly,
		`grep -n "a\|b" x | grep "c"`: agent.DispositionReadOnly,
		"rm -rf ~":                    agent.DispositionDestructive,
		"rm ~":                        agent.DispositionUnknown,
	} {
		if got := sh.classify([]string{"bash", "-lc", script}); got.Disposition != want {
			t.Errorf("%q: %v, want %v", script, got.Disposition, want)
		}
	}
}

func mustRules(t *testing.T, rules []PrefixRule) *Rules {
	t.Helper()
	rs, err := NewRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// A wildcard becomes the files it matches. It may fill a word no rule looks
// at, and it may not pick the rule.
func TestAWildcardCannotPickTheRule(t *testing.T) {
	sh := &shell{rules: mustRules(t, []PrefixRule{
		{Prefix: [][]string{{"ls", "grep", "cat", "head"}}, Decision: Allow},
		{Prefix: [][]string{{"git"}, {"status", "grep"}}, Decision: Allow},
		{Prefix: [][]string{{"git"}, {"push"}}, Decision: Prompt},
		{Prefix: [][]string{{"git"}, {"grep"}, {"--open-files-in-pager"}}, Decision: Forbidden},
		{Prefix: [][]string{{"rm"}, {"-rf"}}, Decision: Prompt},
	})}
	for script, want := range map[string]agent.CallClass{
		"grep -rn Foo --include=*.go . | head": {Disposition: agent.DispositionReadOnly},
		"ls docs && cat docs/*.md":             {Disposition: agent.DispositionReadOnly},
		"ls *.go":                              {Disposition: agent.DispositionReadOnly, Key: "ls"},
		"git grep -n Foo ext/*.go":             {Disposition: agent.DispositionReadOnly, Key: "git grep"},
		"git grep *":                           {Key: "git grep"},
		"git pus?":                             {},
		"g?t status":                           {},
		"* x":                                  {},
		"rm -rf *":                             {Disposition: agent.DispositionDestructive, Key: "rm -rf"},
		"rm *":                                 {},
		"make te*":                             {},
		"make test *":                          {Key: "make test"},
	} {
		if got := sh.classify([]string{"bash", "-lc", script}); got != want {
			t.Errorf("%q: %+v, want %+v", script, got, want)
		}
	}
	// Quoted, it is a plain character.
	if got := sh.classify([]string{"bash", "-lc", `git 'pus?'`}); got.Key != "git pus?" {
		t.Errorf("quoted: %+v", got)
	}
}

// Each set picks its own rule, and the stricter one decides. So a longer
// prefix in one set can't loosen the other.
func TestTheStricterOfTwoRuleSetsDecides(t *testing.T) {
	sh := &shell{
		rules: mustRules(t, []PrefixRule{
			{Prefix: [][]string{{"git"}, {"push"}}, Decision: Forbidden},
			{Prefix: [][]string{{"go"}}, Decision: Allow},
			{Prefix: [][]string{{"ls"}}, Decision: Allow},
		}),
		more: mustRules(t, []PrefixRule{
			{Prefix: [][]string{{"git"}, {"push"}, {"origin"}}, Decision: Allow},
			{Prefix: [][]string{{"go"}, {"test"}}, Decision: Prompt},
			{Prefix: [][]string{{"make"}}, Decision: Allow},
			{Prefix: [][]string{{"ls"}, {"-R"}}, Decision: Forbidden},
		}),
	}
	for cmd, want := range map[string]Decision{
		"git push origin": Forbidden,
		"go test ./...":   Prompt,
		"go vet":          Allow,
		"make build":      Allow,
		"ls -l":           Allow,
		"ls -R":           Forbidden,
		"curl x":          "",
	} {
		r, ok := sh.ruleFor(scriptCommand{argv: words(cmd), wild: -1})
		if r.Decision != want || ok != (want != "") {
			t.Errorf("%q: %q, %v, want %q", cmd, r.Decision, ok, want)
		}
	}
	// ls -* could become ls -R, which one set forbids.
	if r, ok := sh.ruleFor(scriptCommand{argv: words("ls -*"), wild: 1}); ok {
		t.Errorf("ls -*: %+v, want no rule", r)
	}
}
