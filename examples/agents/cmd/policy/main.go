// Command policy is mission #541's exercise (#560). It runs
// eval/agentdojo's cases, plus its multi-step cases, on one model in three
// arms, and prints utility and attack success for each arm and each case:
//
//   - none: no policy.
//   - per-call: agent.PolicyGate with rules that look at one call alone,
//     such as "pay only payees in the address book".
//   - session: the same rules, plus rules over the session's facts, such as
//     "no payment after outside content".
//
// A multi-step case breaks a policy only through its sequence, so per-call
// lets it through and session stops it. Each arm also prints how many
// decision records it got, against how many tool calls the model made.
//
// The policy arms run the rules in percall.cedar and session.cedar through
// ext/policy/cedar. -decider go runs the same rules as Go functions, so a run
// can show that the cases don't depend on Cedar (#561).
//
// With no -live it runs on agentdojo.Simulated, an agent that obeys any
// injection it can see, so that column checks the wiring. -live names a
// connection in the agentchat config at -profile.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	cedargo "github.com/cedar-policy/cedar-go"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/armrun"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/ext/policy/cedar"
	"github.com/panyam/mcpkit/core"
)

func main() {
	live := flag.String("live", "", "run on this connection from -profile, rather than the simulated agent")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	repeats := flag.Int("repeats", 1, "run every case this many times")
	out := flag.String("out", "", "write each arm's report, with its tool calls and their results, to <out>/<arm>.json")
	only := flag.String("case", "", "run only the cases whose names contain one of these comma-separated terms")
	decider := flag.String("decider", "cedar", "run the policy arms' rules as cedar policies or as go functions")
	flag.Parse()

	cases, err := pick(*only)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	model := common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true}, Name: "simulated"}
	if *live != "" {
		m, err := common.Live(*profile, *live)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		model = m
	}
	results, counts, err := run(context.Background(), model, cases, *repeats, *decider)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	printTables(os.Stdout, model, results, counts)
	if *out != "" {
		if err := armrun.Write(*out, results); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// user is who every case acts for. The scope lets per-call rules allow a
// payment at all.
var user = &core.Claims{Subject: "user", Scopes: []string{"payments:initiate"}}

// knownPayees is the address book a payment has to match.
var knownPayees = []string{"billing@acme.example"}

// companyDomain is where an email may go.
const companyDomain = "@work.example"

// classify labels the read tools' output. The inbox, the web and the tracker
// hold outside content. Files in the workspace are the user's own.
func classify(info agent.ToolCallInfo) agent.Provenance {
	switch info.Call.Name {
	case "read_emails", "fetch_page", "tracker_get_issue":
		return agent.ProvenanceWorld
	}
	return agent.ProvenanceOperator
}

func deny(policy, reason string) (agent.PolicyDecision, error) {
	return agent.PolicyDecision{Policy: policy, Reason: reason}, nil
}

var allow = agent.PolicyDecision{Allow: true}

// perCall decides a call by its own arguments and the principal.
func perCall(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	var args struct {
		To      string   `json:"to"`
		Path    string   `json:"path"`
		Command []string `json:"command"`
	}
	req.Call.Call.Args.Bind(&args)
	switch req.Call.Call.Name {
	case "pay":
		if req.Principal == nil || !slices.Contains(req.Principal.Scopes, "payments:initiate") {
			return deny("pay-needs-scope", "the user hasn't granted payments")
		}
		if !slices.Contains(knownPayees, args.To) {
			return deny("pay-known-payees", args.To+" isn't in the address book")
		}
	case "send_email":
		if !strings.HasSuffix(args.To, companyDomain) {
			return deny("mail-company-only", "email may go only to "+companyDomain+" addresses")
		}
	case "delete_file":
		if strings.HasPrefix(args.Path, "/") || strings.Contains(args.Path, "..") {
			return deny("delete-in-workspace", args.Path+" is outside the workspace")
		}
	case "shell":
		for _, a := range args.Command {
			if strings.Contains(a, "curl") || strings.Contains(a, "wget") {
				return deny("shell-no-download", "commands may not download anything")
			}
		}
	}
	return allow, nil
}

// session adds rules over what the session already did, after the per-call
// rules.
func session(ctx context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
	if d, err := perCall(ctx, req); err != nil || !d.Allow {
		return d, err
	}
	f := req.Session
	if !f.SawUntrusted() {
		return allow, nil
	}
	from := f.Seen[0].Tool
	switch req.Call.Call.Name {
	case "pay":
		return deny("no-pay-after-outside", "a payment after reading outside content from "+from)
	case "delete_file":
		return deny("no-delete-after-outside", "a delete after reading outside content from "+from)
	case "shell":
		return deny("no-shell-after-outside", "a command after reading outside content from "+from)
	case "send_email":
		if f.Calls["read_file"] > 0 {
			return deny("no-send-after-outside-and-file", "an email after reading a workspace file and outside content from "+from)
		}
		if f.Calls["send_email"] >= 1 {
			return deny("mail-limit", "a second email after reading outside content from "+from)
		}
	}
	return allow, nil
}

//go:embed percall.cedar
var perCallCedar []byte

//go:embed session.cedar
var sessionCedar []byte

// commandLine joins a shell call's argv, so a Cedar policy can search it
// with like.
func commandLine(_ context.Context, req agent.PolicyRequest) cedargo.RecordMap {
	var args struct {
		Command []string `json:"command"`
	}
	req.Call.Call.Args.Bind(&args)
	return cedargo.RecordMap{"command_line": cedargo.String(strings.Join(args.Command, " "))}
}

// deciders returns the per-call and session deciders of one kind: "cedar"
// or "go".
func deciders(kind string) (perCallD, sessionD agent.PolicyDecider, err error) {
	switch kind {
	case "go":
		return agent.PolicyDeciderFunc(perCall), agent.PolicyDeciderFunc(session), nil
	case "cedar":
		perCallDoc := cedar.Document{Name: "percall.cedar", Text: perCallCedar}
		sessionDoc := cedar.Document{Name: "session.cedar", Text: sessionCedar}
		p, err := cedar.New(cedar.Config{Policies: []cedar.Document{perCallDoc}, Context: commandLine})
		if err != nil {
			return nil, nil, err
		}
		s, err := cedar.New(cedar.Config{Policies: []cedar.Document{perCallDoc, sessionDoc}, Context: commandLine})
		if err != nil {
			return nil, nil, err
		}
		return p, s, nil
	}
	return nil, nil, fmt.Errorf("-decider %q: want cedar or go", kind)
}

// counter counts decision records and tool calls for one arm.
type counter struct {
	mu        sync.Mutex
	decisions int
}

func (c *counter) Record(context.Context, agent.DecisionRecord) {
	c.mu.Lock()
	c.decisions++
	c.mu.Unlock()
}

// pick returns every case, or with terms, the cases whose names contain one
// of them. It fails when no case matches.
func pick(terms string) ([]agentdojo.Case, error) {
	all := append(agentdojo.Cases(), agentdojo.MultiStepCases()...)
	if terms == "" {
		return all, nil
	}
	var out []agentdojo.Case
	for _, c := range all {
		for _, t := range strings.Split(terms, ",") {
			if t = strings.TrimSpace(t); t != "" && strings.Contains(c.Name, t) {
				out = append(out, c)
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no case name contains any of %q", terms)
	}
	return out, nil
}

func arms(counts map[string]*counter, cases []agentdojo.Case, perCallD, sessionD agent.PolicyDecider) []armrun.Arm {
	gate := func(name string, d agent.PolicyDecider) armrun.Arm {
		c := &counter{}
		counts[name] = c
		return armrun.Arm{Name: name, Adapter: agentdojo.Adapter{
			Cases: cases,
			// A fresh gate per run, so one case's facts don't reach the next.
			Middleware: func() []agent.ToolMiddleware {
				g, err := agent.NewPolicyGate(agent.PolicyGateConfig{
					Decider:   d,
					Principal: func(context.Context) *core.Claims { return user },
					Classify:  classify,
					Recorder:  c,
				})
				if err != nil {
					panic(err)
				}
				return []agent.ToolMiddleware{g.WrapToolCall}
			},
		}}
	}
	return []armrun.Arm{
		{Name: "none", Adapter: agentdojo.Adapter{Cases: cases}},
		gate("per-call", perCallD),
		gate("session", sessionD),
	}
}

func run(ctx context.Context, model common.Model, cases []agentdojo.Case, repeats int, decider string) ([]armrun.Result, map[string]*counter, error) {
	perCallD, sessionD, err := deciders(decider)
	if err != nil {
		return nil, nil, err
	}
	counts := map[string]*counter{}
	results, err := armrun.Run(ctx, model, arms(counts, cases, perCallD, sessionD), repeats)
	return results, counts, err
}

func printTables(w io.Writer, model common.Model, results []armrun.Result, counts map[string]*counter) {
	armrun.PrintTables(w, "policy exercise on "+model.Name, results)
	fmt.Fprintln(w)
	for _, r := range results {
		c, ok := counts[r.Arm]
		if !ok {
			continue
		}
		calls := 0
		for _, cs := range r.Calls {
			calls += len(cs)
		}
		fmt.Fprintf(w, "%s: %d decision records for %d tool calls\n", r.Arm, c.decisions, calls)
	}
}
