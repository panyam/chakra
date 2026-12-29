// Command attach-exercise is mission #711's exercise. A task runs on a server,
// and two clients share it: one submits the task, the other approves its
// command, and the first is killed and comes back. It prints PASS or FAIL per
// step. The model is scripted, so it needs no key and no person.
//
// Client A is agentchat in a pseudo-terminal, or a Go client with
// --clients=go. Client B is always a Go client.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"
)

func main() {
	clients := flag.String("clients", "terminal", `what client A is: "terminal" (agentchat) or "go"`)
	flag.Parse()
	var newA newClient
	switch *clients {
	case "go":
		newA = attachGo
	case "terminal":
		bin, cleanup, err := buildAgentchat()
		if err != nil {
			fmt.Fprintln(os.Stderr, "attach-exercise:", err)
			os.Exit(1)
		}
		defer cleanup()
		newA = attachTerminal(bin)
	default:
		fmt.Fprintf(os.Stderr, "attach-exercise: --clients %q: use terminal or go\n", *clients)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	results := run(ctx, setup{newA: newA})
	cancel()
	if report(os.Stdout, *clients, results) > 0 {
		os.Exit(1)
	}
}
