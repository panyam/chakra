// Package common is what every agent in examples/agents builds on (mission
// #349): the Agent type, running a ladder on a model (Climb), reading
// connections from an agentchat profile, an agentchat config for an agent,
// and a demokit walk through an agent's ladder (Walk). An agent package
// exports Agent() Agent and fills in only what is its own.
package common

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/demokit"
)

// Agent is one agent's ladder and what it runs on.
type Agent struct {
	// Name is the agent's directory under examples/agents.
	Name string
	// Ladder builds the agent's steps and eval. It can start what the steps
	// share, such as a tool server, and stop releases it once the ladder has
	// run. stop is never nil when err is nil.
	Ladder func(ctx context.Context) (l eval.Ladder, stop func(), err error)
	// Ladders holds other ladders over the same eval, by name, such as
	// codeq's "effort". The exercise runs one only when asked, with -ladder
	// or make exercise LADDER=<name>.
	Ladders map[string]func(ctx context.Context) (l eval.Ladder, stop func(), err error)
	// Instructions is the system prompt every step starts from.
	Instructions string
	// Scripted is the stand-in model CI runs the ladder on.
	Scripted func() agent.Provider
	// ScriptedFrontier is the stand-in for the frontier model on a scripted
	// run, for a ladder with a step that reads EscalationsOf. Nil means the
	// scripted run has no frontier model.
	ScriptedFrontier func() agent.Provider
	// MaxSteps caps each turn. Zero means 8.
	MaxSteps int
	// Serial is true for an agent whose cases share state, such as
	// codefix's one workspace. Its cases have to run one at a time, so
	// CheckPar refuses more.
	Serial bool
	// Chat sets the agent up for agentchat, as its last step, for its make
	// chat target. Nil means the agent can't run there yet.
	Chat func() (ChatSetup, error)

	// About is the walk's opening section: the job, the eval, and anything
	// the steps share, such as a tool server. Nil gives a generic one.
	About []string
	// StepNotes says why each step exists, by step name, as a note on that
	// step of the walk. A step with no note gets none.
	StepNotes map[string]string
	// Walk lays out the walk. It gets the demo and a Walker with the
	// default pieces, and can put its own sections and steps between them.
	// Nil means DefaultWalk.
	Walk func(d *demokit.Demo, w *Walker)
}

// CheckPar returns an error when a can't run par cases at once. A Serial
// agent's parallel cases would edit and grade each other's state, and
// the table would look like real misses.
func (a Agent) CheckPar(par int) error {
	if a.Serial && par > 1 {
		return fmt.Errorf("agents: %s's cases share state and run one at a time, so PAR=%d would mix them up. Leave PAR unset", a.Name, par)
	}
	return nil
}

// WithLadder returns a with its ladder called name in place of Ladder. An
// empty name returns a as it is.
func (a Agent) WithLadder(name string) (Agent, error) {
	if name == "" {
		return a, nil
	}
	l, ok := a.Ladders[name]
	if !ok {
		return a, fmt.Errorf("agents: %s has no ladder %q. It has %s", a.Name, name, strings.Join(slices.Sorted(maps.Keys(a.Ladders)), ", "))
	}
	a.Ladder = l
	return a, nil
}

// Static adapts a ladder that starts nothing to Agent.Ladder.
func Static(l func() eval.Ladder) func(context.Context) (eval.Ladder, func(), error) {
	return func(context.Context) (eval.Ladder, func(), error) { return l(), func() {}, nil }
}

// ChatSetup is what an agentchat config needs to run an agent: its prompt
// and the MCP servers it calls. Steps that are code, such as a stuck
// detector or a TurnEnd hook, have no config field, so agentchat runs
// without them.
type ChatSetup struct {
	Instructions string
	Servers      []ChatServer
}

// ChatServer is one stdio MCP server in an agentchat config.
type ChatServer struct {
	ID      string   `json:"id"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Dir     string   `json:"dir,omitempty"`
}

type escalationsKey struct{}

type modelKey struct{}

// ModelOf returns the model that Climb or Walk runs the ladder on, as they
// put it in ctx, and false outside a run. A ladder reads it to shape its
// steps to the model, such as codeq's effort ladder asking only for the
// levels the model's provider sends.
func ModelOf(ctx context.Context) (eval.Model, bool) {
	m, ok := ctx.Value(modelKey{}).(eval.Model)
	return m, ok
}

// EscalationsOf returns the escalation models that Climb or Walk put in
// ctx, cheapest first, and nil when the run has none.
func EscalationsOf(ctx context.Context) []eval.Model {
	ms, _ := ctx.Value(escalationsKey{}).([]eval.Model)
	return ms
}

// withEscalations puts m's escalations in ctx for a's ladder, and returns m
// with their prices added to its own. A scripted run with none gets a's
// ScriptedFrontier, when a has one.
func withEscalations(ctx context.Context, a Agent, m eval.Model) (context.Context, eval.Model) {
	if len(m.Escalations) == 0 && !m.Live && a.ScriptedFrontier != nil {
		m.Escalations = []eval.Model{{Provider: a.ScriptedFrontier(), Name: "scripted-frontier"}}
	}
	if len(m.Escalations) == 0 {
		return ctx, m
	}
	prices := eval.Prices{}
	maps.Copy(prices, m.Prices)
	for _, e := range m.Escalations {
		maps.Copy(prices, e.Prices)
	}
	if len(prices) > 0 {
		m.Prices = prices
	}
	return context.WithValue(ctx, escalationsKey{}, m.Escalations), m
}

// Climb runs a's ladder on m. It fails only when the ladder can't start.
// When progress isn't nil, Climb writes each step to it as the step starts,
// and each case as it finishes: PASS or FAIL, time, cost when priced, the
// question, and why a failed case failed.
func Climb(ctx context.Context, a Agent, m eval.Model, progress io.Writer) (eval.LadderReport, error) {
	ctx, m = withEscalations(ctx, a, m)
	l, stop, err := a.Ladder(context.WithValue(ctx, modelKey{}, m))
	if err != nil {
		return eval.LadderReport{}, err
	}
	defer stop()
	steps := a.MaxSteps
	if steps == 0 {
		steps = 8
	}
	base := agent.RunnerConfig{Provider: m.Provider, Instructions: a.Instructions, MaxSteps: steps}
	suite := eval.Suite{Config: base, ModelName: m.Name, Prices: m.Prices, Repeats: m.Repeats, Concurrency: m.Concurrency, Live: m.Live, Journal: journalOf(m)}
	if progress != nil {
		fmt.Fprintf(progress, "%s on %s: %d steps, %d cases each\n", a.Name, m.Label(), len(l.Steps), len(l.Cases))
		for i := range l.Steps {
			l.Steps[i] = announce(l.Steps[i], i, len(l.Steps), progress)
		}
		suite.OnCase = func(_ int, r eval.CaseReport) { fmt.Fprintln(progress, caseLine(r)) }
	}
	return l.Run(ctx, suite), nil
}

// announce wraps s so it prints its header when the ladder reaches it.
func announce(s eval.Step, i, n int, w io.Writer) eval.Step {
	configure := s.Configure
	s.Configure = func(c agent.RunnerConfig) (agent.RunnerConfig, error) {
		fmt.Fprintf(w, "[%d/%d %s]\n", i+1, n, s.Name)
		if configure == nil {
			return c, nil
		}
		return configure(c)
	}
	return s
}

// caseLine is one finished case: verdict, time, cost and question, then
// what the model answered and what the case wanted, then for a failure the
// first reason it failed.
func caseLine(r eval.CaseReport) string {
	verdict := "PASS"
	if !r.Pass {
		verdict = "FAIL"
	}
	line := fmt.Sprintf("  %s %5.1fs", verdict, r.Elapsed.Seconds())
	if r.Cost != nil {
		line += fmt.Sprintf("  $%.5f", *r.Cost)
	}
	line += "  " + r.Case

	got := r.Answer
	if got == "" {
		got = "(no answer)"
	}
	line += "\n         got  " + clip(got)
	want := ""
	for _, sc := range r.Scores {
		if sc.Want != "" && (want == "" || !sc.Pass) {
			want = sc.Want
		}
	}
	if want != "" {
		line += "\n         want " + clip(want)
	}
	if r.Pass {
		return line
	}
	return line + "\n         " + clip(redact(why(r)))
}

// why is the reason a case failed. A harness or turn error comes first,
// since a scorer sees only its effect, such as "Rows: no answer" for an
// HTTP 429. With no answer, a failing NoError comes next, because it names
// the tool that failed, such as a sub-agent. Otherwise it is the first
// failing scorer.
func why(r eval.CaseReport) string {
	if r.RunErr != "" {
		return r.RunErr
	}
	if r.TurnErr != "" {
		return r.TurnErr
	}
	first := ""
	for _, sc := range r.Scores {
		if sc.Pass {
			continue
		}
		reason := sc.Name + ": " + sc.Detail
		if r.Answer == "" && sc.Name == "NoError" {
			return reason
		}
		if first == "" {
			first = reason
		}
	}
	return first
}

// keyRE matches an API key in an error, as a URL's key parameter or a
// Google key, so a case line never prints one.
var keyRE = regexp.MustCompile(`(key=)[^&\s"]+|AIza[0-9A-Za-z_-]{10,}`)

func redact(text string) string {
	return keyRE.ReplaceAllStringFunc(text, func(m string) string {
		if strings.HasPrefix(m, "key=") {
			return "key=REDACTED"
		}
		return "REDACTED"
	})
}

// clip puts text on one line, joining its lines with " | ", and cuts it to
// 110 bytes.
func clip(text string) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	one := strings.Join(lines, " | ")
	if len(one) > 110 {
		one = one[:107] + "..."
	}
	return one
}

// Models builds a run's model from list, a comma-separated list of the
// connections in path, cheapest first. The first runs every step, as Live
// does, and the rest become its Escalations in order. Each entry is a
// connection, and a connection pins its exact model and effort. So two
// versions of one family, or one model at two efforts, are two entries.
func Models(path, list string) (eval.Model, error) {
	var names []string
	seen := map[string]bool{}
	for n := range strings.SplitSeq(list, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if seen[n] {
			return eval.Model{}, fmt.Errorf("agents: %q names %s twice", list, n)
		}
		seen[n] = true
		names = append(names, n)
	}
	if len(names) == 0 {
		return eval.Model{}, fmt.Errorf("agents: no connections in %q", list)
	}
	m, err := surfaces.LiveModel(path, names[0])
	if err != nil {
		return eval.Model{}, err
	}
	for _, n := range names[1:] {
		e, err := surfaces.LiveModel(path, n)
		if err != nil {
			return eval.Model{}, err
		}
		m.Escalations = append(m.Escalations, e)
	}
	return m, nil
}

// ChatConfig writes an agentchat config that runs a as its last step. It
// copies the connections block of the config at profile, and adds a's
// instructions and MCP servers.
func ChatConfig(a Agent, profile string) ([]byte, error) {
	if a.Chat == nil {
		return nil, fmt.Errorf("agents: %s can't run in agentchat yet", a.Name)
	}
	setup, err := a.Chat()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(profile)
	if err != nil {
		return nil, fmt.Errorf("agents: reading the profile: %w", err)
	}
	var cfg struct {
		Connections json.RawMessage `json:"connections"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("agents: %s: %w", profile, err)
	}
	steps := a.MaxSteps
	if steps == 0 {
		steps = 8
	}
	return json.MarshalIndent(map[string]any{
		"connections":  cfg.Connections,
		"instructions": setup.Instructions,
		"maxSteps":     steps,
		"servers":      setup.Servers,
	}, "", "  ")
}

// ModelFor is the model a command runs a ladder on, from its flags. models
// is a MODELS= list for Models. Without it, live names the base connection
// and frontier one escalation, so LIVE=haiku FRONTIER=sonnet means
// MODELS=haiku,sonnet. With neither models nor live, the base is scripted,
// and frontier still adds a live escalation. models with live or frontier
// is an error, since the two would disagree.
func ModelFor(scripted agent.Provider, profile, models, live, frontier string) (eval.Model, error) {
	if models != "" && (live != "" || frontier != "") {
		return eval.Model{}, fmt.Errorf("agents: MODELS= replaces LIVE= and FRONTIER=, so set one or the other")
	}
	if (models != "" || live != "" || frontier != "") && profile == "" {
		return eval.Model{}, fmt.Errorf("agents: MODELS=, LIVE= and FRONTIER= need a profile, the agentchat config that defines them")
	}
	if models == "" && live != "" {
		models = live
		if frontier != "" {
			models += "," + frontier
		}
		frontier = ""
	}
	if models != "" {
		return Models(profile, models)
	}
	m := eval.Model{Provider: scripted, Name: "scripted"}
	if frontier != "" {
		f, err := surfaces.LiveModel(profile, frontier)
		if err != nil {
			return eval.Model{}, err
		}
		m.Escalations = []eval.Model{f}
	}
	return m, nil
}

// journalOf is m.Journal with its runs kept under m's label, nil when m has
// none.
func journalOf(m eval.Model) eval.Journal {
	if m.Journal == nil {
		return nil
	}
	return labelled{m.Journal, m.Label()}
}

// labelled keeps a journal's runs under one model label, in place of the
// suite's ModelName, which two connections can share.
type labelled struct {
	eval.Journal
	label string
}

func (l labelled) Done(k eval.JournalKey) (eval.CaseReport, bool) {
	k.Model = l.label
	return l.Journal.Done(k)
}

func (l labelled) Record(k eval.JournalKey, r eval.CaseReport) error {
	k.Model = l.label
	return l.Journal.Record(k, r)
}
