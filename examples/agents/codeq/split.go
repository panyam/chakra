package codeq

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/mcpkit/core"
)

// planRules is the prompt for a plan call. The call answers nothing. It
// says whether one lookup answers the question, or how smaller questions
// combine into the answer.
const planRules = `Plan how to answer the question. Don't answer it yet. Reply with a JSON plan.

Use kind "answer" when one lookup answers the question: what one package imports, what imports one package, what calls one function, where a name is declared, or which packages make up a module.

Use kind "split" when the question needs more than one lookup. Put its smaller questions in parts, and say in how how their answers combine:
- "each" walks. parts[0] is the first lookup. parts[1] is the next lookup on one row of an answer, with {row} where the row goes. Code asks parts[1] about every new row until no new row comes back, and the answer is every row reached.
- "union" keeps every row from any part.
- "minus" keeps the rows of parts[0] that no later part has.

Write each smaller question in full, as a question that says whether its rows are functions or packages, such as "Which functions call {row}?" or "Which packages does {row} import?". When the question says "only through", its answer is a minus: first the walk, then the one lookup whose rows it leaves out.

Set within to a module when the question says "in <module>", and only that module's rows stay in the answer. Leave it empty otherwise. Keep "counting only non-test files" in each smaller question when the question says it.`

// planSchema is the JSON schema a plan call's reply follows. Every field is
// required, since Flash-Lite at minimal effort leaves an optional how out
// of a split.
const planSchema = `{"type":"object","properties":{
"kind":{"type":"string","enum":["answer","split"]},
"parts":{"type":"array","items":{"type":"string"}},
"how":{"type":"string","enum":["each","union","minus"]},
"within":{"type":"string"}},
"required":["kind","parts","how","within"]}`

// plan is one plan call's reply.
type plan struct {
	Kind   string   `json:"kind"`
	Parts  []string `json:"parts"`
	How    string   `json:"how"`
	Within string   `json:"within"`
}

// noneAnswer is what a leaf answers when no row does. The leaf's answer
// check takes it, so a walk's last hop ends on its first answer.
const noneAnswer = "none"

// leafNote follows every leaf question.
const leafNote = "\n\nIf there are no such rows, answer " + noneAnswer + "."

const (
	// splitDepth is how deep plans nest. A question at this depth runs as
	// a leaf without a plan.
	splitDepth = 2
	// walkCap is how many hops one each walk asks at most.
	walkCap = 30
)

// splitter runs one case of the split step. It keeps every call's result,
// so the case's usage counts the plans and every leaf.
type splitter struct {
	plan, leaf agent.RunnerConfig
	effort     string
	known      map[string]bool
	results    []eval.Result
}

// splitStep is the split step's driver (#423). Each question first goes to a
// plan call with no tools. A plan of kind answer runs the question through
// the agent. A split solves each part, and code joins their rows. An each
// walk is the hops a model at minimal effort skipped. Code asks the
// one-hop question about every new row, until no new row turns up. The
// leaves run the full agent, at whatever effort the step set, and their
// answer check also takes "none". The case's answer is the joined rows,
// one per line. The plan calls skip the Runner, so they take their effort
// from the driver rather than from the step's effort stage, and a step can
// plan at one level and answer at another.
func splitStep(known []string, effort string) eval.Driver {
	k := map[string]bool{}
	for _, r := range known {
		k[r] = true
	}
	return func(ctx context.Context, cfg agent.RunnerConfig, s eval.Scenario) ([]eval.Result, error) {
		sp := &splitter{plan: cfg, leaf: cfg, effort: effort, known: k}
		sp.leaf.TurnEnd = []agent.TurnEndHook{answerCheck(known, true)}
		rows, err := sp.solve(ctx, s.Turns[0], 0)
		var events []agent.Event
		for _, r := range sp.results {
			events = append(events, r.Events...)
		}
		final := eval.Result{
			Turn:   &agent.TurnResult{Text: strings.Join(rows, "\n"), UsageByModel: map[string]agent.Usage{}},
			Events: events,
		}
		return append(sp.results, final), err
	}
}

// solve answers q with rows, planning first unless q is at splitDepth.
func (sp *splitter) solve(ctx context.Context, q string, depth int) ([]string, error) {
	if depth >= splitDepth {
		return sp.ask(ctx, q)
	}
	p, err := sp.planFor(ctx, q)
	if err != nil {
		return nil, err
	}
	if p.Kind != "split" || len(p.Parts) == 0 {
		return sp.ask(ctx, q)
	}
	if slices.ContainsFunc(p.Parts, func(part string) bool { return strings.Contains(part, "{row}") }) {
		// A part with a {row} is a hop, which only a walk can ask.
		p.How = "each"
	}
	var rows []string
	switch p.How {
	case "each":
		if len(p.Parts) < 2 || !strings.Contains(p.Parts[1], "{row}") {
			return sp.ask(ctx, q)
		}
		if rows, err = sp.solve(ctx, p.Parts[0], depth+1); err != nil {
			return nil, err
		}
		if rows, err = sp.walk(ctx, rows, p.Parts[1]); err != nil {
			return nil, err
		}
	case "minus":
		if rows, err = sp.solve(ctx, p.Parts[0], depth+1); err != nil {
			return nil, err
		}
		for _, part := range p.Parts[1:] {
			drop, err := sp.solve(ctx, part, depth+1)
			if err != nil {
				return nil, err
			}
			rows = slices.DeleteFunc(rows, func(r string) bool { return slices.Contains(drop, r) })
		}
	default:
		for _, part := range p.Parts {
			got, err := sp.solve(ctx, part, depth+1)
			if err != nil {
				return nil, err
			}
			rows = union(rows, got)
		}
	}
	if p.Within != "" {
		rows = slices.DeleteFunc(rows, func(r string) bool { return !strings.HasPrefix(r, p.Within+"/") })
	}
	return rows, nil
}

// walk asks hop about each row, and about each new row that comes back,
// until none is new. It returns every row reached, start included. It asks
// walkCap hops at most.
func (sp *splitter) walk(ctx context.Context, start []string, hop string) ([]string, error) {
	reached := slices.Clone(start)
	asked := 0
	for queue := slices.Clone(start); len(queue) > 0 && asked < walkCap; queue = queue[1:] {
		asked++
		got, err := sp.ask(ctx, strings.ReplaceAll(hop, "{row}", queue[0]))
		if err != nil {
			return nil, err
		}
		for _, r := range got {
			if !slices.Contains(reached, r) {
				reached = append(reached, r)
				queue = append(queue, r)
			}
		}
	}
	return reached, nil
}

// planFor makes one plan call for q, with the schema and no tools. A reply
// that isn't a plan reads as kind answer.
func (sp *splitter) planFor(ctx context.Context, q string) (plan, error) {
	req := agent.ProviderRequest{
		Instructions:   planRules,
		Messages:       []agent.Message{{Role: agent.RoleUser, Text: q}},
		ResponseSchema: core.NewRawJSON([]byte(planSchema)),
		Effort:         sp.effort,
	}
	resp, err := sp.plan.Provider.Generate(ctx, req)
	if err != nil {
		return plan{}, fmt.Errorf("plan for %q: %w", q, err)
	}
	tr := &agent.TurnResult{Text: resp.Text}
	if resp.Usage != nil {
		tr.Usage = *resp.Usage
	}
	sp.results = append(sp.results, eval.Result{Turn: tr})
	var p plan
	if json.Unmarshal([]byte(resp.Text), &p) != nil {
		return plan{Kind: "answer"}, nil
	}
	return p, nil
}

// ask runs q through the leaf agent and returns the rows its answer holds:
// lines that are rows the index knows, once bullets and backticks are
// trimmed.
func (sp *splitter) ask(ctx context.Context, q string) ([]string, error) {
	rs, err := eval.RunScenario(ctx, sp.leaf, eval.Scenario{Name: q, Turns: []string{q + leafNote}})
	sp.results = append(sp.results, rs...)
	if err != nil {
		return nil, err
	}
	last := eval.Final(rs)
	if last.Turn == nil {
		return nil, nil
	}
	var rows []string
	for _, line := range strings.Split(last.Turn.Text, "\n") {
		if line = strings.Trim(line, " \t-*`"); sp.known[line] && !slices.Contains(rows, line) {
			rows = append(rows, line)
		}
	}
	return rows, nil
}

func union(a, b []string) []string {
	for _, r := range b {
		if !slices.Contains(a, r) {
			a = append(a, r)
		}
	}
	return a
}
