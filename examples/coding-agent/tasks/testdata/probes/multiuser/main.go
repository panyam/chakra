// Probe multiuser serves agentweb's HostService for several users, for
// #544's spec. agentweb has no flag for that. The X-User header names the
// caller. -no-delete hides every store method but agent.RunStore's own, so
// the store is one that can't delete a run. It uses only names #544's base
// has.
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"net/http"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	agentsurfaces "github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/web"
)

type plainStore struct{ agent.RunStore }

func main() {
	addr := flag.String("addr", "", "address to listen on")
	spec := flag.String("session-store", "", "as agentweb's flag")
	noDelete := flag.Bool("no-delete", false, "hide the store's optional methods")
	flag.Parse()
	st, err := agentsurfaces.RunStoreFromSpec(*spec)
	if err != nil {
		log.Fatal(err)
	}
	if *noDelete {
		st = plainStore{st}
	}
	build := func(context.Context) (*host.App, error) {
		cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://stub", Model: "stub"}}
		return host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithRunStore(st),
			host.WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok", FinishReason: "stop"})))
	}
	user := func(r *http.Request) (string, error) { return r.Header.Get("X-User"), nil }
	mgr := web.NewSessionManagerWithStore(build, st)
	log.Fatal(http.ListenAndServe(*addr, web.HandlerWithSessions(mgr, web.WithIdentity(user))))
}
