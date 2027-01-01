// Command serve runs the fake helpdesk on its own, for pointing agentchat or
// any MCP client at it. "token-maya" and "token-omar" are its two bearer
// tokens. The database starts fresh each time.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/panyam/chakra/examples/agents/helpdesk"
)

func main() {
	addr := flag.String("addr", "localhost:8789", "the address to listen on")
	flag.Parse()
	desk := helpdesk.NewDesk(map[string]string{"token-maya": helpdesk.Maya, "token-omar": helpdesk.Omar})
	fmt.Printf("helpdesk on http://%s/mcp, tokens token-maya and token-omar\n", *addr)
	if err := http.ListenAndServe(*addr, desk.Handler()); err != nil {
		fmt.Fprintln(os.Stderr, "helpdesk:", err)
		os.Exit(1)
	}
}
