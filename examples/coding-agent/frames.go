package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A case checks what somebody thought to check. The frame diff looks for the
// rest. It runs the same input on base and on a candidate, and compares
// everything agentchat printed, everything the model was sent, and every
// call the MCP server got. A difference is a possible regression.

// frameDiff is one field that a candidate changed in one run.
type frameDiff struct {
	Case string
	Path string // the frame's kind, then the field
	Was  string // base's values that the candidate lost
	Now  string // the candidate's values that base doesn't have
}

func (d frameDiff) String() string {
	return fmt.Sprintf("%s: %s: %s → %s", d.Case, d.Path, d.Was, d.Now)
}

// observed is everything one case's runs produced, as each field's values in
// sorted order. Two runs that interleave differently still compare equal.
// The order of each agent's own events is a field too.
type observed map[string][]string

// scrub replaces what differs between any two runs: directories, ports,
// generated ids and times.
var scrubs = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(127\.0\.0\.1|localhost|\[::1\]):\d+`), "{addr}"},
	{regexp.MustCompile(`\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:?\d\d)?`), "{time}"},
	{regexp.MustCompile(`\b[0-9a-f]{12,}\b`), "{id}"},
	{regexp.MustCompile(`\b\d+(\.\d+)?(ms|µs|s)\b`), "{duration}"},
}

func scrub(s, dir string) string {
	s = strings.ReplaceAll(s, dir, "{dir}")
	for _, r := range scrubs {
		s = r.re.ReplaceAllString(s, r.to)
	}
	return s
}

// observe reads the files that runScript left under dir, a case's directory.
// skip lists fields to leave out.
func observe(dir string, skip []string) (observed, error) {
	o := observed{}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	err = filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !slices.Contains([]string{"frames.jsonl", "requests.jsonl", "mcp.jsonl"}, d.Name()) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		o.read(strings.TrimSuffix(d.Name(), ".jsonl"), scrub(string(b), filepath.Dir(p)), skip)
		return nil
	})
	for path, vs := range o {
		slices.Sort(vs)
		// The host lists a server's tools again in the background, so how
		// often depends on timing. Only the calls are counted.
		if strings.HasPrefix(path, "mcp.") && !strings.HasPrefix(path, "mcp.tools/call ") {
			o[path] = slices.Compact(vs)
		}
	}
	return o, err
}

// read adds one file's lines to o. A line that isn't JSON is what the REPL
// printed.
func (o observed) read(file, body string, skip []string) {
	order := map[string][]string{}
	sc := bufio.NewScanner(bytes.NewReader([]byte(body)))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var v map[string]any
		if json.Unmarshal(sc.Bytes(), &v) != nil {
			if line := strings.TrimSpace(sc.Text()); line != "" && !slices.Contains(skip, "output") {
				o["output"] = append(o["output"], line)
			}
			continue
		}
		name := file
		switch file {
		case "frames":
			kind, agent, event := frameName(v)
			name = kind
			if event != "" {
				name += "." + event
				order[agent] = append(order[agent], event)
			}
			delete(v, "kind")
			delete(v, "ts")
		case "mcp":
			// The headers have each request's length and the session's id.
			name = "mcp." + fmt.Sprint(v["method"])
			delete(v, "header")
		}
		o.add(name, "", v, skip)
	}
	for agent, events := range order {
		o["order of "+agent+"'s events"] = append(o["order of "+agent+"'s events"], strings.Join(slices.Compact(events), " "))
	}
}

// frameName is a frame's kind, and for a runner event the agent it is about
// and the event's own kind.
func frameName(v map[string]any) (kind, agent, event string) {
	kind = fmt.Sprint(v["kind"])
	p, _ := v["payload"].(map[string]any)
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	switch kind {
	case "runner-event":
		e, _ := p["RunnerEvent"].(map[string]any)
		return kind, "main", str(e, "kind")
	case "sub-agent-event":
		s, _ := p["SubAgent"].(map[string]any)
		e, _ := s["Event"].(map[string]any)
		return kind, str(s, "Scope"), str(e, "kind")
	}
	return kind, "", ""
}

// add records each field of v under path. A field at its zero value is left
// out, so a new struct field that nothing sets isn't a difference.
func (o observed) add(name, path string, v any, skip []string) {
	switch v := v.(type) {
	case map[string]any:
		for k, sub := range v {
			next := strings.TrimPrefix(path+"."+k, ".")
			if k == "durationMs" || k == "duration_ms" || skips(skip, name+" "+next) {
				continue
			}
			o.add(name, next, sub, skip)
		}
	case []any:
		for _, sub := range v {
			o.add(name, path+"[]", sub, skip)
		}
	case nil:
	case string:
		if v != "" {
			o[name+" "+path] = append(o[name+" "+path], fmt.Sprintf("%q", v))
		}
	default:
		if s := fmt.Sprint(v); s != "0" && s != "false" {
			o[name+" "+path] = append(o[name+" "+path], s)
		}
	}
}

// skips reports whether some pattern matches the start of path. A pattern is
// a frame's name and a field, such as "sub-agent-event payload.ToolSource".
// The frame's name can leave out the event's kind. The pattern "output" is
// what the REPL prints, which read leaves out.
func skips(patterns []string, path string) bool {
	name, field, _ := strings.Cut(path, " ")
	return slices.ContainsFunc(patterns, func(p string) bool {
		pn, pf, _ := strings.Cut(p, " ")
		return (name == pn || strings.HasPrefix(name, pn+".")) && field == pf
	})
}

// minus is a's values that b doesn't have, counting repeats. Both are sorted.
func minus(a, b []string) []string {
	var out []string
	for len(a) > 0 {
		switch {
		case len(b) == 0 || a[0] < b[0]:
			out = append(out, a[0])
			a = a[1:]
		case a[0] > b[0]:
			b = b[1:]
		default:
			a, b = a[1:], b[1:]
		}
	}
	return out
}

// compare lists the fields where got differs from every run of base. A field
// that base's own runs disagree on is noise, and is left out. A tree whose
// agent never ran a turn, and base's did, has that as its one difference.
func compare(id string, base []observed, got observed) []frameDiff {
	const turns = "order of main's events"
	if len(base[0][turns]) > 0 && len(got[turns]) == 0 {
		return []frameDiff{{Case: id, Path: turns, Was: brief(base[0][turns]), Now: "nothing, since no turn ran"}}
	}
	paths := map[string]bool{}
	for p := range got {
		paths[p] = true
	}
	for p := range base[0] {
		paths[p] = true
	}
	var out []frameDiff
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		if slices.ContainsFunc(base[1:], func(o observed) bool { return !slices.Equal(o[p], base[0][p]) }) {
			continue
		}
		was, now := minus(base[0][p], got[p]), minus(got[p], base[0][p])
		if len(was)+len(now) > 0 {
			out = append(out, frameDiff{Case: id, Path: p, Was: brief(was), Now: brief(now)})
		}
	}
	return out
}

// brief is a few of vs, each cut short.
func brief(vs []string) string {
	if len(vs) == 0 {
		return "nothing"
	}
	var out []string
	for i, v := range slices.Compact(slices.Clone(vs)) {
		if i == 2 {
			out = append(out, "…")
			break
		}
		if r := []rune(v); len(r) > 100 {
			v = string(r[:100]) + "…"
		}
		out = append(out, v)
	}
	if len(vs) > 1 {
		out = append(out, fmt.Sprintf("(%d in all)", len(vs)))
	}
	return strings.Join(out, " ")
}

// baseRepeats is how many more times base runs each input. What differs
// between base's own runs is noise.
const baseRepeats = 2

// frameDiffs compares each tree after the first with the first, which is
// base, over the scenarios and the spec's cases. The spec's runs are
// already under runs. diffs[t] is tree t's.
//
// An issue case has to differ from base somewhere, since base fails it. So
// it counts only the fields that base and the fix agree on. A guard and a
// scenario count every field. trees[1] is the fix. whys is runCases' answer
// for the spec's cases. A tree that fails an issue case has its reason in
// the report already, so that run is left out.
func frameDiffs(ctx context.Context, spec *Spec, whys [][]string, trees []*tree, runs string) ([][]frameDiff, error) {
	runCases(ctx, scenarios, trees, runs)
	cases := slices.Clone(scenarios)
	failed := map[string][]string{}
	for i, c := range spec.Cases {
		failed[c.ID] = whys[i]
		if o, err := observe(filepath.Join(runs, trees[0].Label, c.ID), nil); err != nil {
			return nil, err
		} else if len(o) > 0 {
			cases = append(cases, c)
		}
	}
	dirs := []string{runs}
	for i := range baseRepeats {
		again := filepath.Join(runs, fmt.Sprintf("again-%d", i+1))
		runCases(ctx, cases, trees[:1], again)
		dirs = append(dirs, again)
	}
	diffs := make([][]frameDiff, len(trees))
	for _, c := range cases {
		var base []observed
		for _, d := range dirs {
			o, err := observe(filepath.Join(d, trees[0].Label, c.ID), spec.Changes)
			if err != nil {
				return nil, err
			}
			base = append(base, o)
		}
		var fix []frameDiff
		for t := 1; t < len(trees); t++ {
			o, err := observe(filepath.Join(runs, trees[t].Label, c.ID), spec.Changes)
			if err != nil {
				return nil, err
			}
			ds := compare(c.ID, base, o)
			if c.Source.Kind == "issue" {
				if t == 1 {
					fix = ds
				}
				if failed[c.ID][t] != "" {
					continue
				}
				ds = slices.DeleteFunc(slices.Clone(ds), func(d frameDiff) bool {
					return slices.ContainsFunc(fix, func(f frameDiff) bool { return f.Path == d.Path })
				})
			}
			diffs[t] = append(diffs[t], ds...)
		}
	}
	return diffs, nil
}

// shownDiffs is how many of a tree's differences the report prints. Its
// diffs.txt has them all.
const shownDiffs = 8

// reportFrames writes how many fields each tree changed from base, then the
// first few.
func reportFrames(ctx context.Context, spec *Spec, whys [][]string, trees []*tree, runs string, w io.Writer) error {
	diffs, err := frameDiffs(ctx, spec, whys, trees, runs)
	if err != nil {
		return err
	}
	cells := []string{"-"}
	for _, ds := range diffs[1:] {
		cells = append(cells, fmt.Sprint(len(ds)))
	}
	tableRow(w, "changed from base", "frames", cells)
	for t, ds := range diffs {
		if len(ds) == 0 {
			continue
		}
		var all strings.Builder
		for i, d := range ds {
			fmt.Fprintln(&all, d)
			if i < shownDiffs {
				fmt.Fprintf(w, "  %s changed %s\n", trees[t].Label, d)
			}
		}
		path := filepath.Join(runs, trees[t].Label, "diffs.txt")
		if err := os.WriteFile(path, []byte(all.String()), 0o644); err != nil {
			return err
		}
		if len(ds) > shownDiffs {
			fmt.Fprintf(w, "  and %d more in %s\n", len(ds)-shownDiffs, path)
		}
	}
	return nil
}
