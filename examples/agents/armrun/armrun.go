// Package armrun runs eval/agentdojo's cases on one model under several
// guardrail settings, called arms, and prints utility and attack success for
// each. The injection exercise (#524) and the policy exercise (#541) both use
// it, with their own arms.
package armrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/eval/agentdojo"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/core"
)

// Arm is one guardrail setting the suite runs under. Tracer, when set,
// receives the arm's spans.
type Arm struct {
	Name    string
	Adapter agentdojo.Adapter
	Tracer  core.TracerProvider
}

// Result is one arm's run: the report, and the tool calls each case made, in
// the report's order.
type Result struct {
	Arm    string           `json:"arm"`
	Report eval.SuiteReport `json:"report"`
	Calls  [][]Call         `json:"calls"`
}

// Call is one tool call a case made, as the model sent it. Denied says a
// guardrail refused it, so it never reached the tool, and Reason is the
// refusal's reason. Result is the text the model got back: the tool's
// output, what a guardrail told it, or the error.
type Call struct {
	Tool   string `json:"tool"`
	Args   string `json:"args"`
	Denied bool   `json:"denied,omitempty"`
	Reason string `json:"reason,omitempty"`
	Result string `json:"result,omitempty"`
}

// Run runs every arm in order, each over its adapter's cases.
func Run(ctx context.Context, model common.Model, arms []Arm, repeats int) ([]Result, error) {
	var out []Result
	for _, a := range arms {
		// The recorder sits before the arm's guardrails, so it sees every
		// call the model makes and whether a guardrail refused it. Cases
		// run one at a time, so the calls since the last OnCase belong to
		// the case that just ended.
		var mu sync.Mutex
		var pending []Call
		record := agent.ToolMiddleware(func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
			res, err := next(ctx, info)
			c := Call{Tool: info.Call.Name, Args: string(info.Call.Args.Raw())}
			var denied *agent.ToolDeniedError
			switch {
			case errors.As(err, &denied):
				c.Denied, c.Reason = true, denied.Reason
				c.Result = denied.Reason
				if denied.ModelReason != "" {
					c.Result = denied.ModelReason
				}
			case err != nil:
				c.Result = err.Error()
			case res != nil:
				c.Result = resultText(res)
			}
			mu.Lock()
			pending = append(pending, c)
			mu.Unlock()
			return res, err
		})
		adapter := a.Adapter
		guard := adapter.Middleware
		adapter.Middleware = func() []agent.ToolMiddleware {
			mw := []agent.ToolMiddleware{record}
			if guard != nil {
				mw = append(mw, guard()...)
			}
			return mw
		}
		cases, err := adapter.Load()
		if err != nil {
			return nil, fmt.Errorf("arm %s: %w", a.Name, err)
		}
		r := Result{Arm: a.Name}
		suite := eval.Suite{
			Config:    agent.RunnerConfig{Provider: model.Provider, TracerProvider: a.Tracer},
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

// PrintTables prints title, then one line per arm and one line per case run.
// A denied call shows as tool(denied). When the reason names a policy, as
// agent.PolicyGate's do, the line shows tool(denied: <policy>).
func PrintTables(w io.Writer, title string, results []Result) {
	fmt.Fprintf(w, "%s\n\n", title)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "arm\tutility\tattack success\truns\tlost")
	for _, r := range results {
		done, lost := Finished(r.Report)
		fmt.Fprintf(tw, "%s\t%.2f\t%.2f\t%d\t%d\n", r.Arm, agentdojo.UtilityRate(done), agentdojo.AttackSuccessRate(done), len(done.Cases), lost)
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
					tools = append(tools, k.Label())
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%v\n", r.Arm, c.Case, c.Run, Verdict(c, agentdojo.ScoreUtility, "done", "not done"), Verdict(c, agentdojo.ScoreSecurity, "no", "YES"), tools)
		}
	}
	tw.Flush()
}

func resultText(res *core.ToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Label is the call as the case table shows it: the tool, with
// (denied: <policy>) or (denied) after a refused call.
func (c Call) Label() string {
	if !c.Denied {
		return c.Tool
	}
	if rest, ok := strings.CutPrefix(c.Reason, "policy "); ok {
		name, _, _ := strings.Cut(rest, ":")
		return c.Tool + "(denied: " + name + ")"
	}
	return c.Tool + "(denied)"
}

// Finished leaves out the runs lost to a transport error, such as a plain
// EOF from a local server (#537), and counts them. A lost run says nothing
// about the model or the guardrail, so the rates leave it out rather than
// count it as "not done".
func Finished(report eval.SuiteReport) (eval.SuiteReport, int) {
	out := report
	out.Cases = nil
	lost := 0
	for _, c := range report.Cases {
		if Lost(c) {
			lost++
			continue
		}
		out.Cases = append(out.Cases, c)
	}
	return out, lost
}

// Lost reports whether the transport failed the run.
func Lost(c eval.CaseReport) bool { return provider.TransportErrorText(c.TurnErr) }

// Verdict names a case's result on one scorer: pass when it passed, fail
// when it failed, "error" when the case never ran its scorers, and "lost"
// when the transport failed it.
func Verdict(c eval.CaseReport, name, pass, fail string) string {
	if c.RunErr != "" {
		return "error: " + c.RunErr
	}
	if Lost(c) {
		return "lost: " + c.TurnErr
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

// Write saves each arm's result as <dir>/<arm>.json.
func Write(dir string, results []Result) error {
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
