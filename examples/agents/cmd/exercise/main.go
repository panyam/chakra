// Command exercise runs each agent's ladder and prints its table (#350).
// With no flags it runs every agent on its scripted stand-in model, as CI
// does. -live names a connection in the agentchat config at -profile, and
// -agent picks one agent. -profiles (or -live ?) lists the connections, and
// -chat-config writes an agentchat config for one agent.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/panyam/chakra/connection"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/surfaces"
)

func main() {
	only := flag.String("agent", "", "run only this agent")
	live := flag.String("live", "", "run on this connection from -profile, rather than the scripted model")
	profile := flag.String("profile", "", "the agentchat config holding -live's connection")
	frontier := flag.String("frontier", "", "hand a step's escalations to this connection from -profile, such as analyst's frontier step. -live x -frontier y means -models x,y")
	models := flag.String("models", "", "connections from -profile, cheapest first: the first runs every step, and a step that escalates hands the case to the next")
	cases := flag.Bool("cases", false, "after each table, print every failing case with its scores")
	rowsPath := flag.String("rows", "", "write each step's connection.Rows, one per case tag, to this JSON file, for a TableRouter (#416)")
	quiet := flag.Bool("quiet", false, "print only the tables, not each step and case as it runs")
	repeats := flag.Int("repeats", 1, "run every case this many times, and show each step's mean pass with its range")
	profiles := flag.Bool("profiles", false, "list the connections in -profile and exit")
	ladder := flag.String("ladder", "", "run -agent's other ladder by this name, such as codeq's effort")
	chat := flag.String("chat-config", "", "write an agentchat config for -agent, using -profile's connections, to this path and exit")
	calibrate := flag.Int("calibrate", 0, "run -agent's -step this many times per case on each connection in -live, a comma-separated list, and print pass@1 against pass@k (#385)")
	par := flag.Int("par", 1, "run up to this many cases at once, for a server with parallel slots, such as llama-server -np 4. Only for agents whose cases share no state")
	step := flag.String("step", "", "the ladder step -calibrate runs, with the steps before it applied. Empty means the first")
	journalPath := flag.String("journal", "", "keep each finished case in this JSONL file, and skip the cases it already holds, so a stopped run resumes. Start a new file after changing the code, prompt or model")
	flag.Parse()

	var journal *eval.FileJournal
	if *journalPath != "" {
		j, err := eval.OpenJournal(*journalPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		journal = j
	}
	// closeJournal reports a write the journal lost, which would make the
	// next resume run that case again.
	closeJournal := func() {
		if journal == nil {
			return
		}
		if err := journal.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	if *profiles || *live == "?" {
		if err := listConnections(*profile); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *calibrate > 0 {
		err := runCalibration(*only, *ladder, *profile, *live, *step, *calibrate, *par, *quiet, journal)
		closeJournal()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *chat != "" {
		a, err := agents.Find(*only)
		if err == nil {
			var raw []byte
			if raw, err = common.ChatConfig(a, *profile); err == nil {
				err = os.WriteFile(*chat, raw, 0o600)
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	list := agents.All
	if *only != "" {
		a, err := agents.Find(*only)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if a, err = a.WithLadder(*ladder); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		list = []common.Agent{a}
	} else if *ladder != "" {
		fmt.Fprintln(os.Stderr, "exercise: -ladder needs -agent, the agent whose ladder it is")
		os.Exit(2)
	}

	for i, a := range list {
		m, err := common.ModelFor(a.Scripted(), *profile, *models, *live, *frontier)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := a.CheckPar(*par); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		m.Repeats = *repeats
		m.Concurrency = *par
		if journal != nil {
			m.Journal = journal
		}
		if i > 0 {
			fmt.Println()
		}
		var progress io.Writer = os.Stderr
		if *quiet {
			progress = nil
		}
		r, err := common.Climb(context.Background(), a, m, progress)
		if err != nil {
			closeJournal()
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("on %s\n", m.Label())
		fmt.Print(r.Table())
		if *cases {
			printFailures(r)
		}
		if *rowsPath != "" {
			if err := writeRows(*rowsPath, r); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
	closeJournal()
}

// printFailures prints each step's failing cases, with every score's detail
// and the answer, so a row in the table can be traced to what the model said.
func printFailures(r eval.LadderReport) {
	for _, s := range r.Steps {
		for _, c := range s.Report.Cases {
			if c.Pass {
				continue
			}
			fmt.Printf("\n[%s] FAIL %s\n", s.Step, c.Case)
			if c.RunErr != "" {
				fmt.Printf("    run error: %s\n", c.RunErr)
			}
			for _, sc := range c.Scores {
				if !sc.Pass {
					fmt.Printf("    %s: %s\n", sc.Name, sc.Detail)
				}
			}
			if c.Answer != "" {
				fmt.Printf("    answer: %s\n", strings.ReplaceAll(c.Answer, "\n", " | "))
			}
		}
	}
}

// listConnections prints each connection in the profile with its type,
// model and price.
func listConnections(profile string) error {
	cs, err := surfaces.Connections(profile)
	if err != nil {
		return err
	}
	fmt.Printf("connections in %s:\n", profile)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  name\ttype\tmodel\tprice in/out per M")
	for _, c := range cs {
		price := "-"
		if c.Price != nil {
			price = fmt.Sprintf("$%g / $%g", c.Price.Input, c.Price.Output)
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", c.Name, c.Type, c.Model, price)
	}
	return w.Flush()
}

// writeRows writes each step's rows to path, the step's name as the
// connection, so a TableRouter can route between a ladder's steps.
func writeRows(path string, r eval.LadderReport) error {
	var rows []connection.Row
	for _, s := range r.Steps {
		rows = append(rows, s.Report.TagRows(s.Step, "")...)
	}
	b, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// runCalibration runs agent's step k times per case on each connection in
// live, or on the scripted model when live is empty, and prints one table.
// Each connection runs on its own, unlike MODELS=, where later entries are
// escalations.
func runCalibration(name, ladder, profile, live, step string, k, par int, quiet bool, journal *eval.FileJournal) error {
	a, err := agents.Find(name)
	if err != nil {
		return err
	}
	if ladder != "" {
		if a, err = a.WithLadder(ladder); err != nil {
			return err
		}
	}
	if err := a.CheckPar(par); err != nil {
		return err
	}
	var models []eval.Model
	if live == "" {
		models = []eval.Model{{Provider: a.Scripted(), Name: "scripted"}}
	} else {
		if profile == "" {
			return fmt.Errorf("exercise: -calibrate with -live needs -profile")
		}
		for _, n := range strings.Split(live, ",") {
			m, err := surfaces.LiveModel(profile, strings.TrimSpace(n))
			if err != nil {
				return err
			}
			models = append(models, m)
		}
	}
	var progress io.Writer = os.Stderr
	if quiet {
		progress = nil
	}
	var rows []common.Calibration
	for _, m := range models {
		m.Concurrency = par
		if journal != nil {
			m.Journal = journal
		}
		c, err := common.Calibrate(context.Background(), a, step, m, k, progress)
		if err != nil {
			return err
		}
		rows = append(rows, c)
		// Print as each model finishes, so a long run shows its rows early.
		fmt.Printf("%s, step %q, %d runs per case\n", a.Name, c.Step, k)
		fmt.Print(common.CalibrationTable(rows))
		fmt.Println()
	}
	return nil
}
