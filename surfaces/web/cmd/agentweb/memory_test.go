package main

import (
	"context"
	"encoding/json"
	"flag"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

func memoryFromFlags(t *testing.T, args ...string) memoryOptions {
	t.Helper()
	var m memoryOptions
	fs := flag.NewFlagSet("agentweb", flag.ContinueOnError)
	m.addFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return m
}

// Imagine two people with a session each on one server. One tells the agent
// a door code, and the other asks what it remembers.
func TestSessionsDoNotShareMemory(t *testing.T) {
	shared := store.NewInMemoryMemoryStore()
	for _, tc := range []struct {
		name string
		runs agent.RunStore
		mem  agent.MemoryStore
	}{
		{"a store per App", nil, nil},
		{"one store, as with postgres", store.NewInMemoryRunStore(), shared},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := appOptions{store: tc.runs}
			var err error
			if o.memory, err = memoryFromFlags(t, "--memory").spec(o, "", false); err != nil {
				t.Fatal(err)
			}
			o.memory.Store = tc.mem
			run := func(id, tool, args string) string {
				stub := chakratest.NewStubProvider(
					chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: tool, Args: core.NewRawJSON(json.RawMessage(args))}}},
					chakratest.StubTurn{Text: "done"})
				app, err := surfaces.BuildApp(o.spec(&host.Config{}, host.WithProvider(stub)))
				if err != nil {
					t.Fatal(err)
				}
				defer app.Close()
				if tc.runs != nil {
					if err := app.AttachRun(context.Background(), id); err != nil {
						t.Fatal(err)
					}
				}
				if err := app.RunTurn(context.Background(), "go"); err != nil {
					t.Fatal(err)
				}
				msgs := stub.Requests()[1].Messages
				return msgs[len(msgs)-1].Text
			}
			if got := run("alice", "remember", `{"value":"the door code is 4417"}`); strings.Contains(got, "rror") {
				t.Fatalf("remember: %s", got)
			}
			if got := run("bob", "recall", `{"query":"door"}`); strings.Contains(got, "4417") {
				t.Errorf("bob's session recalled alice's note: %s", got)
			}
			if tc.runs != nil {
				if got := run("alice", "recall", `{"query":"door"}`); !strings.Contains(got, "4417") {
					t.Errorf("alice's own session lost the note: %s", got)
				}
			}
		})
	}
}

func TestMemoryFlags(t *testing.T) {
	if s, err := memoryFromFlags(t).spec(appOptions{}, "", false); s != nil || err != nil {
		t.Errorf("without --memory: %+v, %v", s, err)
	}
	if _, err := memoryFromFlags(t, "--memory", "--memory-embed-model", "e").spec(appOptions{}, "", true); err == nil {
		t.Error("--byok accepted an embedding model on the server's key")
	}
}
