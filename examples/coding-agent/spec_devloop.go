package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The devloop tasks are about dagbump, its command that plans releases across
// repos. Each case makes a few small git repos, points a manifest at them, and
// reads what the tree's dagbump prints.

// demoRepo is one project in a case's manifest. Its files go in one commit,
// with Tag on it, and Change adds a second commit that no release has.
type demoRepo struct {
	Name   string
	Files  map[string]string
	Tag    string
	Change bool
}

var (
	demoBase = demoRepo{Name: "base", Files: map[string]string{"go.mod": "module example.com/base\n\ngo 1.22\n"}, Tag: "v0.1.0", Change: true}
	demoUI   = demoRepo{Name: "uikit", Files: map[string]string{"package.json": `{"name": "@acme/uikit", "version": "1.0.0"}`}, Tag: "v1.0.0", Change: true}
	demoWeb  = demoRepo{Name: "web", Files: map[string]string{"package.json": usesUI("web", true)}}
)

// usesUI is a package.json that depends on uikit.
func usesUI(name string, private bool) string {
	return fmt.Sprintf(`{"name": %q, "version": "1.0.0", "private": %v, "dependencies": {"@acme/uikit": "^1.0.0"}}`, name, private)
}

// kitWith is a Go library whose .dagbump.yaml is config.
func kitWith(config string) demoRepo {
	return demoRepo{Name: "kit", Tag: "v0.1.0", Files: map[string]string{
		"go.mod": "module example.com/kit\n\ngo 1.22\n", "Dockerfile": "FROM scratch\n", ".dagbump.yaml": config}}
}

// dagbump is the tree's dagbump over a case's repos.
type dagbump struct {
	lab *Lab
	bin string
	env []string
	dir string // relative to the tree, where dagbump runs
}

func newDagbump(l *Lab, repos ...demoRepo) (*dagbump, error) {
	bin, err := l.Bin("dagbump", ".", "./cmd/dagbump")
	if err != nil {
		return nil, err
	}
	manifest := "owners: [acme]\nprojects:\n"
	for _, r := range repos {
		dir := filepath.Join(l.Dir, "src", r.Name)
		for name, body := range r.Files {
			if err := writeUnder(dir, name, body+"\n"); err != nil {
				return nil, err
			}
		}
		git := func(args ...string) error {
			_, err := run(dir, "git", append([]string{"-c", "user.name=spec", "-c", "user.email=spec@example.com"}, args...)...)
			return err
		}
		steps := [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", "git@github.com:acme/" + r.Name + ".git"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}}
		if r.Tag != "" {
			steps = append(steps, []string{"tag", r.Tag})
		}
		for _, s := range steps {
			if err := git(s...); err != nil {
				return nil, err
			}
		}
		if r.Change {
			if err := writeUnder(dir, "change.txt", "one\n"); err != nil {
				return nil, err
			}
			if err := git("add", "-A"); err != nil {
				return nil, err
			}
			if err := git("commit", "-q", "-m", "feat: a change in "+r.Name); err != nil {
				return nil, err
			}
		}
		manifest += fmt.Sprintf("  - {name: %s, path: %q, remote: github.com/acme/%s}\n", r.Name, dir, r.Name)
	}
	// dagbump runs in a folder of its own, where plan --write leaves its file.
	if err := writeUnder(l.Dir, "manifest.yaml", manifest); err != nil {
		return nil, err
	}
	if err := writeUnder(l.Dir, "run/.keep", ""); err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(l.Tree, filepath.Join(l.Dir, "run"))
	if err != nil {
		return nil, err
	}
	env := append([]string{"DAGBUMP_MANIFEST=" + filepath.Join(l.Dir, "manifest.yaml"), "HOME=" + l.Dir, "NO_COLOR=1"}, offline...)
	return &dagbump{lab: l, bin: bin, env: env, dir: rel}, nil
}

func writeUnder(dir, name, body string) error {
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(body), 0o644)
}

// says runs dagbump with args, and fails unless each pattern matches what it
// prints. A pattern that starts with ! must not match. ^ and $ are a line's.
func (d *dagbump) says(args string, patterns ...string) error {
	r, err := d.lab.Command(d.dir, d.env, d.bin, strings.Fields(args)...)
	if err != nil {
		return err
	}
	for _, p := range patterns {
		p, not := strings.CutPrefix(p, "!")
		if regexp.MustCompile(`(?m)`+p).MatchString(r.Out) == not {
			want := "doesn't match"
			if not {
				want = "matches"
			}
			return fmt.Errorf("dagbump %s %s %q (exit %d):\n%s", args, want, p, r.Exit, strings.TrimSpace(r.Out))
		}
	}
	return nil
}

// onDagbump is a case's Do: dagbump over repos, given to check.
func onDagbump(repos []demoRepo, check func(*dagbump) error) func(*Lab) error {
	return func(l *Lab) error {
		d, err := newDagbump(l, repos...)
		if err != nil {
			return err
		}
		return check(d)
	}
}

// devloop #57: a project whose .dagbump.yaml doesn't load is missing from
// list, status and plan --changed.

const (
	qDev57List   = "`list` shows the project with its load error"
	qDev57Warn   = "`status` and `plan --changed` report it as a clone warning"
	qDev57Broken = "A project with a broken `.dagbump.yaml`"
)

// noGroup has the issue's own mistake, a match with no capture group. notYAML
// doesn't parse at all.
const (
	noGroup = `version_files: [{file: Dockerfile, match: 'VERSION=\S+'}]`
	notYAML = `version_files: [`
)

var specDevloop57 = Spec{
	Issue: 57,
	Cases: []Case{
		{
			ID:     "list-shows-the-load-error",
			Source: Issue(qDev57List),
			Do: onDagbump([]demoRepo{demoBase, kitWith(noGroup)}, func(d *dagbump) error {
				return d.says("list", `\bkit\b`, `capture group`)
			}),
		},
		{
			ID:     "list-shows-a-yaml-error",
			Source: Issue(qDev57Broken),
			Do: onDagbump([]demoRepo{demoBase, kitWith(notYAML)}, func(d *dagbump) error {
				return d.says("list", `\bkit\b.*yaml`)
			}),
		},
		{
			ID:     "status-counts-a-clone-warning",
			Source: Issue(qDev57Warn),
			Do: onDagbump([]demoRepo{demoBase, kitWith(noGroup)}, func(d *dagbump) error {
				return d.says("status", `\b1 clone warning`, `\bkit\b.*capture group`)
			}),
		},
		{
			ID:     "plan-changed-reports-it",
			Source: Issue(qDev57Warn),
			Do: onDagbump([]demoRepo{demoBase, kitWith(noGroup)}, func(d *dagbump) error {
				return d.says("plan --changed", `\bkit\b.*capture group`, `release +base\b`)
			}),
		},
		{
			ID:     "plan-by-name-still-fails",
			Source: Guard("plan kit says why kit didn't load (#39)"),
			Do: onDagbump([]demoRepo{demoBase, kitWith(noGroup)}, func(d *dagbump) error {
				return d.says("plan kit", `\bkit\b.*capture group`, `!release +kit`)
			}),
		},
		{
			ID:     "no-warning-when-all-load",
			Source: Guard("a project that loads is listed, and nothing warns about it"),
			Do: onDagbump([]demoRepo{demoBase, kitWith("kind: lib")}, func(d *dagbump) error {
				if err := d.says("list", `^kit +lib +v0\.1\.0`, `^base +lib +v0\.1\.0`, `!(?i)error`); err != nil {
					return err
				}
				return d.says("status", `\b0 clone warnings`, `!capture group`)
			}),
		},
	},
}

// devloop #49: an npm-only app with a private package.json never joins a plan.

const (
	qDev49Plan  = "A private package in an app unit pulls that unit into the plan as an `update`."
	qDev49Graph = "`graph` lists the dependency for an npm-only app."
	qDev49Count = "It should count only the units without notes."
)

// needNotes matches the count in plan --write's summary line, whatever the
// words between it and "need".
var needNotes = regexp.MustCompile(`(\d+)[^\d,;:]* need`)

// stillNeedNotes writes a plan for base and uikit, fills in the first filled of
// them, and carries it over. It returns the summary's count.
func stillNeedNotes(d *dagbump, filled int) (int, error) {
	if err := d.says("plan base uikit --write", `need bump and notes`); err != nil {
		return 0, err
	}
	path := filepath.Join(d.lab.Dir, "run", "dagbump.plan")
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	plan := strings.Replace(string(b), `bump: ""`, `bump: minor`, filled)
	plan = strings.Replace(plan, `notes: ""`, `notes: Adds a change.`, filled)
	if err := os.WriteFile(filepath.Join(d.lab.Dir, "run", "old.plan"), []byte(plan), 0o644); err != nil {
		return 0, err
	}
	r, err := d.lab.Command(d.dir, d.env, d.bin, "plan", "base", "uikit", "--write", "--carry", "old.plan")
	if err != nil {
		return 0, err
	}
	if r.Exit != 0 {
		return 0, fmt.Errorf("plan --write --carry exits %d: %s", r.Exit, lastLine(r.Out))
	}
	for line := range strings.Lines(r.Out) {
		if !strings.HasPrefix(line, "wrote ") {
			continue
		}
		// With every note carried, the line may leave the count out.
		m := needNotes.FindStringSubmatch(line)
		if m == nil {
			return 0, nil
		}
		return strconv.Atoi(m[1])
	}
	return 0, fmt.Errorf("plan --write --carry prints no summary: %s", lastLine(r.Out))
}

var specDevloop49 = Spec{
	Issue: 49,
	Cases: []Case{
		{
			ID:     "private-npm-app-joins-the-plan",
			Source: Issue(qDev49Plan),
			Do: onDagbump([]demoRepo{demoUI, demoWeb}, func(d *dagbump) error {
				return d.says("plan uikit", `release +uikit\b`, `update +web\b`)
			}),
		},
		{
			ID:     "app-package-in-a-folder-joins-too",
			Source: Issue(qDev49Plan),
			Do: onDagbump([]demoRepo{demoUI, {Name: "site", Files: map[string]string{"frontend/package.json": usesUI("site", true)}}}, func(d *dagbump) error {
				return d.says("plan uikit", `release +uikit\b`, `update +site\b`)
			}),
		},
		{
			ID:     "graph-lists-the-dependency",
			Source: Issue(qDev49Graph),
			Do: onDagbump([]demoRepo{demoUI, demoWeb}, func(d *dagbump) error {
				return d.says("graph", `^ *web\b.*<- uikit\b`)
			}),
		},
		{
			ID:     "carried-notes-are-not-counted",
			Source: Issue(qDev49Count),
			Do: onDagbump([]demoRepo{demoBase, demoUI}, func(d *dagbump) error {
				for filled, want := range []int{2, 1, 0} {
					if got, err := stillNeedNotes(d, filled); err != nil || got != want {
						return fmt.Errorf("with %d of 2 notes carried, the summary counts %d, want %d (%v)", filled, got, want, err)
					}
				}
				return nil
			}),
		},
		{
			ID:     "private-example-in-a-lib-forces-nothing",
			Source: Guard("a private package in a lib doesn't pull the lib into a plan"),
			Do: onDagbump([]demoRepo{demoUI, {Name: "charts", Tag: "v1.0.0", Files: map[string]string{
				"package.json": `{"name": "@acme/charts", "version": "1.0.0"}`, "examples/package.json": usesUI("demo", true)}}}, func(d *dagbump) error {
				return d.says("plan uikit", `release +uikit\b`, `!(release|update) +charts\b`)
			}),
		},
		{
			ID:     "public-npm-lib-still-releases",
			Source: Guard("a library with a public package that depends on uikit is released after it"),
			Do: onDagbump([]demoRepo{demoUI, {Name: "charts", Tag: "v1.0.0", Files: map[string]string{"package.json": usesUI("@acme/charts", false)}}}, func(d *dagbump) error {
				return d.says("plan uikit", `release +uikit\b`, `release +charts\b`)
			}),
		},
	},
}
