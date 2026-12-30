// Command desk opens a support session on Ana's order, and the agent then
// looks up Ben's. Who sits at the desk decides whether it may (#737).
//
//	go run ./support/desk -who lead    # opens it
//	go run ./support/desk -who clerk   # asks you first
//	go run ./support/desk -who temp    # is refused
//
// The model is scripted, so it needs no key.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/panyam/chakra/examples/agents/support"
	"github.com/panyam/mcpkit/core"
)

func main() {
	who := flag.String("who", "clerk", "who sits at the desk: lead, clerk or temp")
	flag.Parse()
	scopes := map[string][]string{"lead": {support.ScopeLead}, "clerk": {support.ScopeClerk}, "temp": nil}
	if _, ok := scopes[*who]; !ok {
		fmt.Fprintf(os.Stderr, "desk: -who %q, want lead, clerk or temp\n", *who)
		os.Exit(2)
	}
	app, err := support.Desk{
		Customer: "Ana",
		Who:      &core.Claims{Subject: *who, Scopes: scopes[*who]},
		Provider: support.TwoOrders(),
		Out:      os.Stdout,
		In:       os.Stdin,
	}.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, "desk:", err)
		os.Exit(1)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "Compare the delivery dates of orders A1 and A2."); err != nil {
		os.Exit(1)
	}
}
