package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// #652: make dev runs every demo under devloop. No case starts the demos,
// since each listens on a fixed port and one may be running already.

const (
	q652Install = "`make dev` checks that devloop is installed (`go install github.com/panyam/devloop@latest`)"
	q652Runs    = "then runs `devloop --auto-ports -c .devloop.yaml`."
	q652Rules   = "A `.devloop.yaml` at the repo root with one rule per demo."
	q652Go      = "A Go change rebuilds the affected binaries"
	q652Index   = "One index page on a fixed port lists every running demo with its address, so a person opens one URL."
	q652Docs    = "A page in `docs/` explains what runs where and how to add a rule. CLAUDE.md gets one line pointing at it."
)

// demos652 are the demos the issue lists, each with a word that a rule or
// the index has to have for it.
var demos652 = []string{"agentweb", "coding", "copilot", "host-exercise", "docs"}

// pathWithout is PATH with no directory that has a program called name.
func pathWithout(name string) string {
	var keep []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(d, name)); err != nil {
			keep = append(keep, d)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// devRule is one rule of a .devloop.yaml: its lines, and the commands in it.
type devRule struct {
	Name     string
	Text     string
	Commands []string
}

var (
	ruleStart = regexp.MustCompile(`^(\s*)-\s+name:\s*["']?([^"'\s]+)`)
	quoted    = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
)

// devRules reads the rules of the tree's .devloop.yaml. devloop takes them as
// a list, and refuses to start on a mapping from name to rule.
func devRules(l *Lab) ([]devRule, error) {
	b, err := os.ReadFile(filepath.Join(l.Tree, ".devloop.yaml"))
	if err != nil {
		return nil, fmt.Errorf("no .devloop.yaml at the repo root")
	}
	var rules []devRule
	in, commands := false, false
	for line := range strings.Lines(string(b)) {
		line = strings.TrimRight(line, "\n")
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '-' {
			in = strings.HasPrefix(line, "rules:")
			continue
		}
		if !in {
			continue
		}
		if m := ruleStart.FindStringSubmatch(line); m != nil {
			rules = append(rules, devRule{Name: m[2]})
			commands = false
		}
		if len(rules) == 0 {
			return nil, fmt.Errorf(".devloop.yaml's rules aren't a list, and devloop refuses to start on it: %q", text)
		}
		r := &rules[len(rules)-1]
		r.Text += line + "\n"
		switch {
		case strings.HasPrefix(text, "commands:"):
			commands = true
			for _, m := range quoted.FindAllStringSubmatch(text, -1) {
				r.Commands = append(r.Commands, m[1]+m[2])
			}
		case commands && strings.HasPrefix(text, "- "):
			r.Commands = append(r.Commands, strings.Trim(text[2:], `"'`))
		default:
			commands = false
		}
	}
	return rules, nil
}

var anyLink = regexp.MustCompile(`href="(https?://[^"]+)"`)

var spec652 = Spec{
	Issue: 652,
	Cases: []Case{
		{
			ID:     "make-dev-says-how-to-install",
			Source: Issue(q652Install),
			Do: func(l *Lab) error {
				r, err := l.Command(".", []string{"PATH=" + pathWithout("devloop")}, "make", "dev")
				if err != nil {
					return err
				}
				if r.Exit == 0 {
					return fmt.Errorf("make dev passes with no devloop installed")
				}
				if want := "go install github.com/panyam/devloop@latest"; !strings.Contains(r.Out, want) {
					return fmt.Errorf("make dev doesn't print %q: %s", want, lastLine(r.Out))
				}
				return nil
			},
		},
		{
			// make -n prints the commands and runs none. The PR left out
			// --auto-ports, since every demo has a fixed port, so the case
			// doesn't ask for it.
			ID:     "make-dev-runs-devloop",
			Source: Issue(q652Runs),
			Do: func(l *Lab) error {
				r, err := l.Command(".", nil, "make", "-n", "dev")
				if err != nil {
					return err
				}
				if r.Exit != 0 {
					return fmt.Errorf("make -n dev exits %d: %s", r.Exit, lastLine(r.Out))
				}
				for line := range strings.Lines(r.Out) {
					if regexp.MustCompile(`\bdevloop\b.*(-c|--config)[ =]\S*\.devloop\.yaml`).MatchString(line) {
						return nil
					}
				}
				return fmt.Errorf("make dev runs no devloop -c .devloop.yaml")
			},
		},
		{
			ID:     "one-rule-per-demo",
			Source: Issue(q652Rules),
			Do: func(l *Lab) error {
				rules, err := devRules(l)
				if err != nil {
					return err
				}
				for _, demo := range demos652 {
					found := false
					for _, r := range rules {
						found = found || len(r.Commands) > 0 && strings.Contains(r.Name+" "+strings.Join(r.Commands, " "), demo)
					}
					if !found {
						return fmt.Errorf("no rule runs the %s demo", demo)
					}
				}
				return nil
			},
		},
		{
			ID:     "a-rule-watches-go-files",
			Source: Issue(q652Go),
			Do: func(l *Lab) error {
				rules, err := devRules(l)
				if err != nil {
					return err
				}
				for _, r := range rules {
					if strings.Contains(r.Text, `**/*.go`) || strings.Contains(r.Text, "host/**") {
						return nil
					}
				}
				return fmt.Errorf("no rule watches the Go files in host/")
			},
		},
		{
			ID:      "index-lists-every-demo",
			Source:  Issue(q652Index),
			Assumes: ".devloop.yaml has a rule with index in its name, and its command takes -addr, as the repo's other servers do",
			Do: func(l *Lab) error {
				rules, err := devRules(l)
				if err != nil {
					return err
				}
				for _, r := range rules {
					if !strings.Contains(r.Name, "index") || len(r.Commands) == 0 {
						continue
					}
					addr, err := l.Addr()
					if err != nil {
						return err
					}
					// Its own port may be taken, and the last -addr wins.
					cmd := fmt.Sprintf("cd '%s' && exec %s -addr %s", l.Tree, r.Commands[0], addr)
					if _, err := l.Start("http://"+addr+"/", "sh", "-c", cmd); err != nil {
						return err
					}
					page, err := l.Get("http://" + addr + "/")
					if err != nil {
						return err
					}
					links := map[string]bool{}
					for _, m := range anyLink.FindAllStringSubmatch(page.Body, -1) {
						links[m[1]] = true
					}
					if len(links) < len(demos652) {
						return fmt.Errorf("the index page has %d links for %d demos", len(links), len(demos652))
					}
					for _, demo := range demos652 {
						if !strings.Contains(page.Body, demo) {
							return fmt.Errorf("the index page doesn't list the %s demo", demo)
						}
					}
					return nil
				}
				return fmt.Errorf("no rule runs an index page")
			},
		},
		{
			ID:     "docs-page-from-claude-md",
			Source: Issue(q652Docs),
			Do: func(l *Lab) error {
				b, err := os.ReadFile(filepath.Join(l.Tree, "CLAUDE.md"))
				if err != nil {
					return err
				}
				// CLAUDE.md can import another file, on a line such as
				// @AGENTS.md.
				guide := string(b)
				for _, m := range regexp.MustCompile(`(?m)^@(\S+)$`).FindAllStringSubmatch(guide, -1) {
					more, _ := os.ReadFile(filepath.Join(l.Tree, m[1]))
					guide += "\n" + string(more)
				}
				for _, p := range regexp.MustCompile(`docs/[A-Za-z0-9_./-]+\.md`).FindAllString(guide, -1) {
					page, _ := os.ReadFile(filepath.Join(l.Tree, p))
					if strings.Contains(string(page), "make dev") && strings.Contains(string(page), ".devloop.yaml") {
						return nil
					}
				}
				return fmt.Errorf("CLAUDE.md points at no docs/ page about make dev and .devloop.yaml")
			},
		},
		{
			ID:     "own-make-targets-stay",
			Source: Guard("each demo still has its own make target"),
			Do: func(l *Lab) error {
				for _, target := range []string{"dogfood-web", "coding-harness-web", "docsite-serve"} {
					r, err := l.Command(".", nil, "make", "-n", target)
					if err != nil {
						return err
					}
					if r.Exit != 0 {
						return fmt.Errorf("make -n %s exits %d: %s", target, r.Exit, lastLine(r.Out))
					}
				}
				return nil
			},
		},
	},
}
