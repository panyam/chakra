package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server"
	"github.com/panyam/chakra/server/hostclient"
)

func TestConnectFlags(t *testing.T) {
	t.Setenv("AGENTCHAT_CONFIG", "from-the-profile.json")
	for _, tc := range []struct {
		args string
		bad  string // empty when the flags are fine
	}{
		{"--connect http://h --session s --token t --ui plain --no-color --context-window 5 --notebook-max-lines 3 --stop-key f2", ""},
		{"--connect http://h --config c.json --workspace w --memory", "--config, --memory, --workspace"},
		{"--connect http://h --session-store memory", "--session-store"},
		{"--token t", "--token needs --connect"},
		{"--config c.json", ""},
	} {
		root, v := newRoot()
		if err := root.ParseFlags(strings.Fields(tc.args)); err != nil {
			t.Fatal(err)
		}
		err := checkConnectFlags(root.Flags(), v)
		if (err == nil) != (tc.bad == "") || err != nil && !strings.Contains(err.Error(), tc.bad) {
			t.Errorf("%s: err = %v, want %q", tc.args, err, tc.bad)
		}
	}
}

func TestExecRefusesConnect(t *testing.T) {
	root, _ := newRoot()
	root.SetArgs([]string{"exec", "--connect", "http://h", "--approve", "ask", "-p", "x"})
	root.SilenceErrors = true
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--connect") {
		t.Errorf("err = %v", err)
	}
}

func TestAttach(t *testing.T) {
	mgr := server.NewSessionManager(func(context.Context) (*host.App, error) {
		return host.NewApp(&host.Config{Model: host.ModelConfig{BaseURL: "http://unused", Model: "m"}}, nil, strings.NewReader(""),
			host.WithProvider(chakratest.NewStubProvider()))
	})
	defer mgr.CloseAll()
	ts := httptest.NewServer(server.Guard(server.HandlerWithSessions(mgr), server.GuardOptions{Token: "sekrit"}))
	defer ts.Close()
	existing, err := hostclient.New(ts.URL, hostclient.Options{Token: "sekrit"}).CreateSession(context.Background(), hostclient.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pages := httptest.NewServer(nil)
	defer pages.Close()

	for _, tc := range []struct{ name, url, token, session, want string }{
		{"an existing session", ts.URL + "/", "sekrit", existing.ID(), ""},
		{"a new session", ts.URL, "sekrit", "", ""},
		{"no token", ts.URL, "", existing.ID(), "--token"},
		{"a wrong token", ts.URL, "nope", "", "--token"},
		{"an unknown session", ts.URL, "sekrit", "nope", `no session "nope"`},
		{"nobody listens", "http://127.0.0.1:1", "", "x", "no server answers"},
		{"not a chakra server", pages.URL, "", "x", "isn't a chakra server"},
		{"no scheme", "localhost:8090", "", "x", "needs an address"},
	} {
		_, v := newRoot()
		v.Set("connect", tc.url)
		v.Set("token", tc.token)
		v.Set("session", tc.session)
		var s *hostclient.Session
		c, err := dial(v)
		if err == nil {
			s, err = attach(context.Background(), v, c)
		}
		switch {
		case tc.want != "":
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
			}
		case err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.session != "" && s.ID() != tc.session, s.ID() == "":
			t.Errorf("%s: session = %q", tc.name, s.ID())
		}
	}
}
