// Command serve runs the fake helpdesk on its own, for pointing agentchat or
// any MCP client at it. The server its people sign in with runs on the same
// address. At startup it signs in Maya and Omar, exchanges each login for the
// agent's helpdesk token, and writes the tokens to -tokens, one file per
// person. Without -tokens it prints them. The tokens and the database start
// fresh each time.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/panyam/chakra/examples/agents/helpdesk"
)

func main() {
	addr := flag.String("addr", "localhost:8789", "the address to listen on")
	dir := flag.String("tokens", "", "the folder to write the tokens to, or empty to print them")
	flag.Parse()
	if err := run(*addr, *dir); err != nil {
		fmt.Fprintln(os.Stderr, "helpdesk:", err)
		os.Exit(1)
	}
}

func run(addr, dir string) error {
	signIn, err := helpdesk.NewSignIn("http://"+addr, 24*time.Hour)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	signIn.Mount(mux)
	mux.Handle("/mcp", helpdesk.NewDesk().Handler(signIn.Validator()))
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() { served <- http.Serve(l, mux) }()

	for _, user := range []string{helpdesk.Maya, helpdesk.Omar} {
		src, err := signIn.DeskTokens(user)
		if err != nil {
			return err
		}
		token, err := src.Token()
		if err != nil {
			return err
		}
		if dir == "" {
			fmt.Printf("%s: %s\n", user, token)
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, user), []byte(token), 0o600); err != nil {
			return err
		}
	}
	fmt.Printf("helpdesk on http://%s/mcp\n", addr)
	if dir != "" {
		fmt.Printf("tokens for maya and omar in %s, good for a day\n", dir)
	}
	return <-served
}
