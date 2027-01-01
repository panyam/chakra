package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// answer is one reply to one variant of one moment.
type answer struct {
	Moment  int    `json:"moment"`
	Variant string `json:"variant"`
	// Tools is every tool the answer called, in order.
	Tools []string `json:"tools,omitempty"`
	// Writes counts its calls to writeTools. Refused has the text of each
	// one that the tool refused on the scratch copy.
	Writes  int      `json:"writes"`
	Refused []string `json:"refused,omitempty"`
	// Ranges counts the edits that gave from, to, after or before, and Edits
	// counts all of edit_file's.
	Ranges int              `json:"ranges"`
	Edits  int              `json:"edits"`
	Calls  []agent.ToolCall `json:"calls,omitempty"`
	Text   string           `json:"text,omitempty"`
	Usage  *agent.Usage     `json:"usage,omitempty"`
	// Err is why there is no answer. Such a row is in no count but its own.
	Err string `json:"error,omitempty"`
}

// job is one variant of one moment, ready to send.
type job struct {
	moment  moment
	variant variant
	req     agent.ProviderRequest
	tree    *tree
}

// tree is a moment's scratch copy. One answer is graded on it at a time.
type tree struct {
	mu sync.Mutex
	*scratch
}

// replay sends every job times times, par at once, and hands each answer to
// done as it arrives.
func replay(ctx context.Context, p agent.Provider, jobs []job, times, par int, done func(answer)) {
	sem := make(chan struct{}, par)
	var wg sync.WaitGroup
	var mu sync.Mutex
	// Each round sends every job once. So a provider that slows down or
	// changes partway affects every variant alike.
	for range times {
		for _, j := range jobs {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				a := j.send(ctx, p)
				mu.Lock()
				defer mu.Unlock()
				done(a)
			})
		}
	}
	wg.Wait()
}

func (j job) send(ctx context.Context, p agent.Provider) answer {
	a := answer{Moment: j.moment.N, Variant: j.variant.Name}
	resp, err := stream(ctx, p, j.req)
	if err != nil {
		a.Err = err.Error()
		return a
	}
	a.Text, a.Calls, a.Usage = resp.Text, resp.ToolCalls, resp.Usage
	if err := j.grade(ctx, &a); err != nil {
		a.Err = "grading: " + err.Error()
	}
	return a
}

func stream(ctx context.Context, p agent.Provider, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	st, err := p.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	var acc agent.DeltaAccumulator
	for {
		d, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return acc.Result(), nil
		}
		if err != nil {
			return nil, err
		}
		acc.Add(d)
	}
}

// grade runs a's write calls on the scratch copy, in order, and no other call.
func (j job) grade(ctx context.Context, a *answer) error {
	j.tree.mu.Lock()
	defer j.tree.mu.Unlock()
	src, err := j.tree.source(j.gradedTools())
	if err != nil {
		return err
	}
	defer src.Close()
	for _, c := range a.Calls {
		a.Tools = append(a.Tools, c.Name)
		if !slices.Contains(writeTools, c.Name) {
			continue
		}
		a.Writes++
		if find(j.req.Tools, c.Name) == nil {
			a.Refused = append(a.Refused, c.Name+" was not offered")
			continue
		}
		c = j.variant.restore(c)
		r, n := ranges(c)
		a.Ranges, a.Edits = a.Ranges+r, a.Edits+n
		if text, refused := j.tree.call(ctx, src, c); refused {
			a.Refused = append(a.Refused, c.Name+": "+clip(strings.ReplaceAll(text, j.tree.dir+"/", "")))
		}
	}
	return j.tree.reset(ctx)
}

// gradedTools is what the variant offers before Rename and Tools change it,
// since the real tool has the real names.
func (j job) gradedTools() []core.ToolDef {
	if j.variant.EditTools == nil {
		return j.moment.Request.Tools
	}
	tools, err := withEditTools(slices.Clone(j.moment.Request.Tools), j.variant.EditTools)
	if err != nil {
		return j.moment.Request.Tools
	}
	return tools
}

// ranges counts the edits in an edit_file call, and the ones that say where
// they go with a range or an insert.
func ranges(c agent.ToolCall) (ranges, edits int) {
	if c.Name != "edit_file" {
		return 0, 0
	}
	var args struct {
		Edits []map[string]any `json:"edits"`
	}
	if c.Args.Bind(&args) != nil {
		return 0, 0
	}
	for _, e := range args.Edits {
		for _, k := range []string{"from", "to", "after", "before"} {
			if s, _ := e[k].(string); s != "" {
				ranges++
				break
			}
		}
	}
	return ranges, len(args.Edits)
}

// tally is a variant's counts over its answers.
type tally struct {
	answers, errors int
	wrote, refused  int
	ranges, edits   int
	tools           map[string]int
	reasons         map[string]int
	usage           agent.Usage
}

func tallies(answers []answer) map[string]*tally {
	out := map[string]*tally{}
	for _, a := range answers {
		t := out[a.Variant]
		if t == nil {
			t = &tally{tools: map[string]int{}, reasons: map[string]int{}}
			out[a.Variant] = t
		}
		if a.Err != "" {
			t.errors++
			continue
		}
		t.answers++
		if a.Usage != nil {
			t.usage = t.usage.Add(*a.Usage)
		}
		if a.Writes > 0 {
			t.wrote++
		}
		if len(a.Refused) > 0 {
			t.refused++
		}
		t.ranges, t.edits = t.ranges+a.Ranges, t.edits+a.Edits
		if len(a.Tools) == 0 {
			t.tools["(no tool)"]++
		} else {
			t.tools[a.Tools[0]]++
		}
		for _, r := range a.Refused {
			t.reasons[alike(r)]++
		}
	}
	return out
}

// report prints a row per variant, the tools each one picked, and the most
// common refusals.
func report(w io.Writer, variants []variant, answers []answer) {
	ts := tallies(answers)
	base := ts[unchanged]
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "variant\tanswers\terrors\twrote\trefused\tp\tedits with ranges\tin/out tokens")
	for _, v := range variants {
		t := ts[v.Name]
		if t == nil {
			continue
		}
		p := "-"
		if v.Name != unchanged && base != nil && base.wrote > 0 && t.wrote > 0 {
			p = fmt.Sprintf("%.3f", fisher(base.refused, base.wrote-base.refused, t.refused, t.wrote-t.refused))
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\t%s\t%d/%d\n", v.Name, t.answers, t.errors, t.wrote,
			share(t.refused, t.wrote), p, share(t.ranges, t.edits), t.usage.InputTokens, t.usage.OutputTokens)
	}
	tw.Flush()
	fmt.Fprintln(w, "\nwrote: answers that called a tool that changes a file. refused: the share of those with a refused call.")
	fmt.Fprintln(w, "p: how often chance alone gives a gap this big from "+unchanged+" (Fisher's exact test).")

	fmt.Fprintln(w, "\nfirst tool called")
	for _, v := range variants {
		if t := ts[v.Name]; t != nil {
			fmt.Fprintf(w, "  %s: %s\n", v.Name, counts(t.tools, 6))
		}
	}
	fmt.Fprintln(w, "\nrefusals")
	for _, v := range variants {
		t := ts[v.Name]
		if t == nil {
			continue
		}
		for _, r := range byCount(t.reasons, 5) {
			fmt.Fprintf(w, "  %s: %dx %s\n", v.Name, t.reasons[r], r)
		}
	}
}

var (
	quoted = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|`[^`]*`")
	number = regexp.MustCompile(`\b\d+\b`)
	hash   = regexp.MustCompile(`\b[0-9a-f]{12}\b`)
)

// alike is a refusal without what differs from call to call, so the same
// mistake counts as one.
func alike(s string) string {
	s = hash.ReplaceAllString(s, "<hash>")
	s = quoted.ReplaceAllStringFunc(s, func(q string) string {
		if len(q) <= 12 && q[0] == '`' {
			return q // a key name, such as `from`
		}
		return `"..."`
	})
	return number.ReplaceAllString(s, "N")
}

func share(n, of int) string {
	if of == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d %.0f%%", n, of, 100*float64(n)/float64(of))
}

func counts(m map[string]int, most int) string {
	var out []string
	for _, k := range byCount(m, most) {
		out = append(out, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(out, ", ")
}

func byCount(m map[string]int, most int) []string {
	keys := slices.Sorted(maps.Keys(m))
	slices.SortStableFunc(keys, func(a, b string) int { return m[b] - m[a] })
	return keys[:min(len(keys), most)]
}

// fisher is the two-sided p-value of Fisher's exact test on the 2x2 table
// a b / c d.
func fisher(a, b, c, d int) float64 {
	row, col, n := a+b, a+c, a+b+c+d
	logp := func(x int) float64 {
		return lchoose(col, x) + lchoose(n-col, row-x) - lchoose(n, row)
	}
	seen, p := logp(a), 0.0
	for x := max(0, row+col-n); x <= min(row, col); x++ {
		if lp := logp(x); lp <= seen+1e-9 {
			p += math.Exp(lp)
		}
	}
	return min(p, 1)
}

func lchoose(n, k int) float64 {
	f := func(x int) float64 { v, _ := math.Lgamma(float64(x + 1)); return v }
	return f(n) - f(k) - f(n-k)
}
