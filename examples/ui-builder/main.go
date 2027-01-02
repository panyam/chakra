// Command ui-builder is mission #605's exercise. An agent and a scripted user
// build one settings screen together, and the user edits it while the agent is
// in the middle of a plan. It prints each edit, whether it validated, and what
// happened to the user's changes. With no -live the model is scripted too, and
// a run that differs from expected.go exits 1.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/profiles"
)

func main() {
	live := flag.String("live", "", "the connection in -profile to run on, such as haiku; empty runs the scripted model")
	profile := flag.String("profile", profiles.File("exercise-agents.json"), "an agentchat config with connections")
	htmlOut := flag.String("html", "", "write the final screen to this file")
	addr := flag.String("serve", "", "serve the screen as a page at this address, such as localhost:8097, in place of the exercise")
	flag.Parse()
	if err := run(*live, *profile, *htmlOut, *addr); err != nil {
		fmt.Fprintln(os.Stderr, "ui-builder:", err)
		os.Exit(1)
	}
}

func run(live, profile, htmlOut, addr string) error {
	requests := session()
	name, model := "scripted", agent.Provider(scripted{requests: requests})
	look := scriptedLook()
	if live != "" {
		m, err := surfaces.LiveModel(profile, live)
		if err != nil {
			return err
		}
		name, model, look = m.Name, m.Provider, liveLook(m.Provider)
	}
	if addr != "" {
		if s, ok := model.(scripted); ok {
			s.pause = 1500 * time.Millisecond
			model = s
		}
		return serve(addr, name, model, look, requests)
	}
	res, err := play(context.Background(), model, look, requests, os.Stdout)
	if err != nil {
		return err
	}
	summarize(os.Stdout, name, res)
	if htmlOut != "" {
		if err := os.WriteFile(htmlOut, []byte(previewPage(res.screen)), 0o644); err != nil {
			return err
		}
	}
	// A live miss is a finding about the model, so only a scripted run fails.
	if live != "" {
		return nil
	}
	if s := surprises(res.outcomes, expectedLosses); len(s) > 0 {
		for _, line := range s {
			fmt.Fprintln(os.Stderr, line)
		}
		return fmt.Errorf("%d results differ from expected.go", len(s))
	}
	return nil
}
