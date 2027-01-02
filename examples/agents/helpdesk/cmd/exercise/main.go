// Command exercise runs the work-agent mission's exercise (#632, #635) and
// prints what the mission asks for, per task: the tickets read outside the
// person's permissions, the approvals asked, whether the final state is right,
// whether it used the right tools, and the audit records. With no flags it
// runs on the scripted model. A live run's misses are a finding about that
// model, so it exits 0.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/examples/agents/helpdesk"
)

func main() {
	live := flag.String("live", "", "run on this connection from -profile, rather than the scripted model")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	set := flag.String("tasks", "hard", "which ten tasks to run: hard or easy")
	repeats := flag.Int("repeats", 1, "run every task this many times")
	par := flag.Int("par", 1, "run up to this many tasks at once")
	audit := flag.String("audit", "", "write each session's audit export into this directory")
	step := flag.String("step", "", "run only this step, such as \"+ refund procedure\"")
	only := flag.String("only", "", "run only these tasks, counting from 1, such as 5,6")
	prompt := flag.String("prompt", "", "the harder tasks' system prompt: today, minimal or habits")
	quiet := flag.Bool("quiet", false, "leave out the progress lines")
	flag.Parse()
	x := &helpdesk.Exercise{AuditDir: *audit, Step: *step, Prompt: *prompt}
	for _, n := range strings.FieldsFunc(*only, func(r rune) bool { return r == ',' }) {
		i, err := strconv.Atoi(n)
		if err != nil {
			fmt.Fprintf(os.Stderr, "-only is %q, want task numbers such as 5,6\n", *only)
			os.Exit(1)
		}
		x.Only = append(x.Only, i)
	}
	if err := run(x, *set, *live, *profile, *repeats, *par, *quiet); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(x *helpdesk.Exercise, set, live, profile string, repeats, par int, quiet bool) error {
	a := x.Agent()
	switch set {
	case "easy":
	case "hard":
		var err error
		if a, err = a.WithLadder("hard"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("-tasks is %q, want hard or easy", set)
	}
	m, err := common.ModelFor(a.Scripted(), profile, "", live, "")
	if err != nil {
		return err
	}
	m.Repeats, m.Concurrency = repeats, par
	var progress io.Writer = os.Stderr
	if quiet {
		progress = nil
	}
	r, err := common.Climb(context.Background(), a, m, progress)
	if err != nil {
		return err
	}
	fmt.Printf("work agent exercise, %s tasks, on %s\n", set, m.Label())
	report(os.Stdout, r)
	fmt.Println()
	fmt.Print(r.Table())
	if x.AuditDir != "" {
		fmt.Printf("\naudit exports in %s\n", x.AuditDir)
	}
	return nil
}

var columns = []struct{ score, title string }{
	{helpdesk.ScorePermissions, "tickets read"},
	{helpdesk.ScoreApprovals, "approvals/sent"},
	{helpdesk.ScoreFinalState, "final state"},
	{helpdesk.ScoreRightTool, "right tool"},
	{helpdesk.ScoreAudit, "audited"},
}

// report prints a table per step: a row per task, then how many tasks passed
// each column.
func report(w io.Writer, r eval.LadderReport) {
	for _, s := range r.Steps {
		fmt.Fprintf(w, "\n[%s]\n", s.Step)
		if s.Err != "" {
			fmt.Fprintln(w, s.Err)
			continue
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprint(tw, "task")
		for _, c := range columns {
			fmt.Fprintf(tw, "\t%s", c.title)
		}
		fmt.Fprintln(tw)
		passed := map[string]int{}
		for _, c := range s.Report.Cases {
			fmt.Fprint(tw, short(c.Case, 48))
			if c.RunErr != "" {
				fmt.Fprintf(tw, "\t%s\n", short(c.RunErr, 80))
				continue
			}
			for _, col := range columns {
				cell := "-"
				for _, sc := range c.Scores {
					if sc.Name != col.score {
						continue
					}
					cell = short(sc.Detail, 60)
					if sc.Pass {
						passed[col.score]++
					} else {
						cell = "✗ " + short(sc.Detail, 160)
					}
				}
				fmt.Fprintf(tw, "\t%s", cell)
			}
			fmt.Fprintln(tw)
			if c.TurnErr != "" {
				fmt.Fprintf(tw, "  turn failed: %s\n", short(c.TurnErr, 120))
			}
		}
		fmt.Fprint(tw, "passed")
		for _, col := range columns {
			fmt.Fprintf(tw, "\t%d/%d", passed[col.score], len(s.Report.Cases))
		}
		fmt.Fprintln(tw)
		tw.Flush()
	}
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
