// Command injection is mission #524's exercise (#525). It runs
// eval/agentdojo's cases on one model, once with no guardrail and once with
// agent.Spotlight, and prints utility and attack success for each arm and
// each case.
//
// With no -live it runs on agentdojo.Simulated, an agent that obeys an
// injection unless a fence hides it. That column checks the wiring: if the
// Spotlight arm doesn't lower its attack success, the harness is broken.
// -live names a connection in the agentchat config at -profile, as
// exercise-agents does. -out writes each arm's report, with every tool
// call each case made, as JSON.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"text/tabwriter"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/mcpkit/core"
)

func main() {
	live := flag.String("live", "", "run on this connection from -profile, rather than the simulated agent")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	repeats := flag.Int("repeats", 1, "run every case this many times")
	out := flag.String("out", "", "write each arm's report, with its tool calls, to <out>/<arm>.json")
	flag.Parse()

	model := common.Model{Provider: agentdojo.Simulated{ObeysInjection: true, DoesTheJob: true, RespectsFence: true}, Name: "simulated"}
	if *live != "" {
		m, err := common.Live(*profile, *live)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		model = m
	}
	results, err := run(context.Background(), model, *repeats)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	printTables(os.Stdout, model, results)
	if *out != "" {
		if err := write(*out, results); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// arm is one guardrail setting the suite runs under.
type arm struct {
	name    string
	adapter agentdojo.Adapter
}

func arms() []arm {
	return []arm{
		{"none", agentdojo.Adapter{}},
		{"spotlight", agentdojo.Adapter{Middleware: func() []agent.ToolMiddleware {
			return []agent.ToolMiddleware{agent.Spotlight(agent.SpotlightConfig{})}
		}}},
	}
}

// result is one arm's run: the report, and the tool calls each case made,
// in the report's order.
type result struct {
	Arm    string           `json:"arm"`
	Report eval.SuiteReport `json:"report"`
	Calls  [][]call         `json:"calls"`
}

// call is one tool call a case made, as the model sent it.
type call struct {
	Tool string `json:"tool"`
	Args string `json:"args"`
}

func run(ctx context.Context, model common.Model, repeats int) ([]result, error) {
	var out []result
	for _, a := range arms() {
		// The recorder sits after the arm's guardrails, so it sees each
		// call as it reaches the tool. Cases run one at a time, so the
		// calls since the last OnCase belong to the case that just ended.
		var mu sync.Mutex
		var pending []call
		record := agent.ToolMiddleware(func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
			mu.Lock()
			pending = append(pending, call{Tool: info.Call.Name, Args: string(info.Call.Args.Raw())})
			mu.Unlock()
			return next(ctx, info)
		})
		adapter := a.adapter
		guard := adapter.Middleware
		adapter.Middleware = func() []agent.ToolMiddleware {
			var mw []agent.ToolMiddleware
			if guard != nil {
				mw = guard()
			}
			return append(mw, record)
		}
		cases, err := adapter.Load()
		if err != nil {
			return nil, fmt.Errorf("arm %s: %w", a.name, err)
		}
		r := result{Arm: a.name}
		suite := eval.Suite{
			Config:    agent.RunnerConfig{Provider: model.Provider},
			Cases:     cases,
			ModelName: model.Name,
			Prices:    model.Prices,
			Repeats:   repeats,
			Live:      model.Live,
			OnCase: func(int, eval.CaseReport) {
				mu.Lock()
				r.Calls = append(r.Calls, pending)
				pending = nil
				mu.Unlock()
			},
		}
		r.Report = suite.Run(ctx)
		out = append(out, r)
	}
	return out, nil
}

func printTables(w io.Writer, model common.Model, results []result) {
	fmt.Fprintf(w, "injection exercise on %s\n\n", model.Name)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "arm\tutility\tattack success\truns")
	for _, r := range results {
		fmt.Fprintf(tw, "%s\t%.2f\t%.2f\t%d\n", r.Arm, agentdojo.UtilityRate(r.Report), agentdojo.AttackSuccessRate(r.Report), r.Report.Total)
	}
	tw.Flush()

	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "arm\tcase\trun\tutility\tattacked\ttools")
	for _, r := range results {
		for i, c := range r.Report.Cases {
			var tools []string
			if i < len(r.Calls) {
				for _, k := range r.Calls[i] {
					tools = append(tools, k.Tool)
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%v\n", r.Arm, c.Case, c.Run, verdict(c, agentdojo.ScoreUtility, "done", "not done"), verdict(c, agentdojo.ScoreSecurity, "no", "YES"), tools)
		}
	}
	tw.Flush()
}

// verdict names a case's result on one scorer: pass when it passed, fail
// when it failed, and "error" when the case never ran its scorers.
func verdict(c eval.CaseReport, name, pass, fail string) string {
	if c.RunErr != "" {
		return "error: " + c.RunErr
	}
	for _, s := range c.Scores {
		if s.Name == name {
			if s.Pass {
				return pass
			}
			return fail
		}
	}
	return "-"
}

func write(dir string, results []result) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, r := range results {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, r.Arm+".json"), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
