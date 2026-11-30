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

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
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
	// run, for a ladder with a step that reads FrontierOf. Nil means the
	// scripted run has no frontier model.
	ScriptedFrontier func() agent.Provider
	// MaxSteps caps each turn. Zero means 8.
	MaxSteps int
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

// Model is what a ladder runs on: a provider, the name its usage is counted
// under, and prices for that name, or nil when the price is unknown.
//
// Repeats runs every case that many times, and the table shows each step's
// mean pass with its lowest and highest run. Zero or one runs each case
// once.
type Model struct {
	Provider agent.Provider
	Name     string
	Prices   eval.Prices
	Repeats  int
	// Live is true for a model built from a connection, whose answers can
	// vary between runs, and false for a scripted stand-in.
	Live bool
	// Frontier, when set, is a bigger model that a ladder step may hand a
	// case to, such as analyst's step that asks it only when drafts
	// disagree. The step reads it with FrontierOf. Its usage counts under
	// its own Name, at its own Prices. make FRONTIER=<connection> sets it.
	Frontier *Model
}

type frontierKey struct{}

type modelKey struct{}

// ModelOf returns the model that Climb or Walk runs the ladder on, as they
// put it in ctx, and false outside a run. A ladder reads it to shape its
// steps to the model, such as codeq's effort ladder asking only for the
// levels the model's provider sends.
func ModelOf(ctx context.Context) (Model, bool) {
	m, ok := ctx.Value(modelKey{}).(Model)
	return m, ok
}

// FrontierOf returns the frontier model that Climb or Walk put in ctx, and
// false when the run has none.
func FrontierOf(ctx context.Context) (Model, bool) {
	m, ok := ctx.Value(frontierKey{}).(*Model)
	if !ok || m == nil {
		return Model{}, false
	}
	return *m, true
}

// withFrontier puts m's frontier model in ctx for a's ladder, and returns
// m with the frontier's prices added to its own. A scripted run with no
// frontier gets a's ScriptedFrontier, when a has one.
func withFrontier(ctx context.Context, a Agent, m Model) (context.Context, Model) {
	if m.Frontier == nil && !m.Live && a.ScriptedFrontier != nil {
		m.Frontier = &Model{Provider: a.ScriptedFrontier(), Name: "scripted-frontier"}
	}
	if m.Frontier == nil {
		return ctx, m
	}
	if m.Prices != nil || m.Frontier.Prices != nil {
		prices := eval.Prices{}
		maps.Copy(prices, m.Prices)
		maps.Copy(prices, m.Frontier.Prices)
		m.Prices = prices
	}
	return context.WithValue(ctx, frontierKey{}, m.Frontier), m
}

// Climb runs a's ladder on m. It fails only when the ladder can't start.
// When progress isn't nil, Climb writes each step to it as the step starts,
// and each case as it finishes: PASS or FAIL, time, cost when priced, the
// question, and why a failed case failed.
func Climb(ctx context.Context, a Agent, m Model, progress io.Writer) (eval.LadderReport, error) {
	ctx, m = withFrontier(ctx, a, m)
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
	suite := eval.Suite{Config: base, ModelName: m.Name, Prices: m.Prices, Repeats: m.Repeats, Live: m.Live}
	if progress != nil {
		fmt.Fprintf(progress, "%s on %s: %d steps, %d cases each\n", a.Name, m.Name, len(l.Steps), len(l.Cases))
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

// Connection is one connection in an agentchat config, as Connections
// lists it.
type Connection struct {
	Name string
	connection.Config
}

// readProfile reads the connections of the agentchat config at path.
func readProfile(path string) (map[string]connection.Config, error) {
	m, _, err := readProfileActive(path)
	return m, err
}

// readProfileActive reads the connections of the agentchat config at path,
// and the name of its active one.
func readProfileActive(path string) (map[string]connection.Config, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("agents: reading the profile: %w", err)
	}
	var cfg struct {
		Connections struct {
			Active      string                       `json:"active"`
			Connections map[string]connection.Config `json:"connections"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, "", fmt.Errorf("agents: %s: %w", path, err)
	}
	return cfg.Connections.Connections, cfg.Connections.Active, nil
}

// Connections lists the connections in the agentchat config at path, by
// name.
func Connections(path string) ([]Connection, error) {
	m, err := readProfile(path)
	if err != nil {
		return nil, err
	}
	var out []Connection
	for _, name := range slices.Sorted(maps.Keys(m)) {
		out = append(out, Connection{Name: name, Config: m[name]})
	}
	return out, nil
}

// Live builds the model for the connection called name in an agentchat
// config at path, the way agentchat builds it (surfaces.ConnectionTypes),
// so an anthropic connection runs on Anthropic's SDK and takes an effort. The connection's Price, when it
// has one, prices the run, cached-input rate included. A name the config lacks is an error
// that lists the names it has. "active", or "1", names the config's active
// connection, so LIVE=1 means "on whatever the profile is set to".
func Live(path, name string) (Model, error) {
	m, active, err := readProfileActive(path)
	if err != nil {
		return Model{}, err
	}
	if name == "active" || name == "1" {
		if active == "" {
			return Model{}, fmt.Errorf("agents: %s sets no active connection. Name one of %s", path, strings.Join(slices.Sorted(maps.Keys(m)), ", "))
		}
		name = active
	}
	c, ok := m[name]
	if !ok {
		return Model{}, fmt.Errorf("agents: %s has no connection %q. It has %s", path, name, strings.Join(slices.Sorted(maps.Keys(m)), ", "))
	}
	p, err := surfaces.ConnectionTypes().Build(c)
	if err != nil {
		return Model{}, fmt.Errorf("agents: connection %q: %w", name, err)
	}
	model := Model{Provider: p, Name: name, Live: true}
	if c.Price != nil {
		model.Prices = eval.Prices{name: *c.Price}
	}
	return model, nil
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
