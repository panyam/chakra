// Command sweep replays the cascade ladder's gates over a finished run's
// journal and prints, for each confidence score, its AUROC and what each
// threshold would have scored and cost (#467). Run it as make sweep
// JOURNAL=<path> from examples/agents/wordprob.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
	"github.com/panyam/chakra/examples/agents/wordprob"
)

func main() {
	journal := flag.String("journal", "", "the cascade ladder's journal, from make exercise LADDER=cascade JOURNAL=<path>")
	profile := flag.String("profile", "", "the agentchat config whose connections' prices cost the lead. Empty leaves costs out")
	flag.Parse()
	if err := run(*journal, *profile); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(journal, profile string) error {
	if journal == "" {
		return fmt.Errorf("sweep: -journal is required")
	}
	runs, err := eval.ReadJournal(journal)
	if err != nil {
		return err
	}
	prices := eval.Prices{}
	if profile != "" {
		cs, err := common.Connections(profile)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if c.Config.Price != nil {
				prices[c.Name] = *c.Config.Price
			}
		}
	}
	out, err := wordprob.Sweep(runs, prices)
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}
