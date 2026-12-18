package a2a

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

// serveRunner serves a Runner on the stub provider's turns, and returns the
// server's base URL.
func serveRunner(t *testing.T, turns ...chakratest.StubTurn) string {
	t.Helper()
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: chakratest.NewStubProvider(turns...)})
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { h.ServeHTTP(w, req) }))
	t.Cleanup(srv.Close)
	h, err = Serve(ServeConfig{
		Runner: r,
		URL:    srv.URL,
		Card: &spec.AgentCard{
			Name:        "Rates Agent",
			Description: "Answers questions about exchange rates.",
			Version:     "1.0.0",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv.URL
}

// A chakra Agent calls a served chakra Runner, so both directions meet.
func TestAServedRunnerAnswersAnA2ACaller(t *testing.T) {
	url := serveRunner(t, chakratest.StubTurn{Text: "10 USD is 9.2 EUR."})
	a, err := NewAgent(context.Background(), Config{URL: url, PollInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	if a.Card().Name != "Rates Agent" || a.Card().SupportedInterfaces[0].URL != url {
		t.Fatalf("card = %+v, want Rates Agent at %s", a.Card(), url)
	}
	res, err := a.Call(context.Background(), "rates_agent", map[string]any{"task": "10 USD in EUR?"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || text(res) != "10 USD is 9.2 EUR." {
		t.Fatalf("result = %+v, want the Runner's reply", res)
	}
}

func TestARunErrorFailsTheTask(t *testing.T) {
	url := serveRunner(t, chakratest.StubTurn{Err: errors.New("model unavailable")})
	a, err := NewAgent(context.Background(), Config{URL: url, PollInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.Call(context.Background(), "rates_agent", map[string]any{"task": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "failed task") || !strings.Contains(text(res), "model unavailable") {
		t.Fatalf("result = %q, want a failed task with the run error", text(res))
	}
}

func TestServeNeedsARunnerAndACard(t *testing.T) {
	r, _ := agent.NewRunner(agent.RunnerConfig{Provider: chakratest.NewStubProvider()})
	for _, c := range []struct {
		cfg  ServeConfig
		want string
	}{
		{ServeConfig{Card: &spec.AgentCard{Name: "x"}, URL: "http://h"}, "requires a Runner"},
		{ServeConfig{Runner: r, URL: "http://h"}, "Card with a Name"},
		{ServeConfig{Runner: r, Card: &spec.AgentCard{Name: "x"}}, "needs a URL"},
	} {
		if _, err := Serve(c.cfg); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("err = %v, want %q", err, c.want)
		}
	}
}
