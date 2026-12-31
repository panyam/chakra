package main

import "strings"

// scenarios are ordinary agentchat runs that no issue is about. The frame
// diff runs them on every task's trees, so a change that breaks a feature
// far from its issue shows up. They use only config that the oldest base
// has.
var scenarios = []Case{
	{
		ID:     "tools",
		Tools:  []SpecTool{{Name: "lookup", Result: "found", ReadOnly: true}, {Name: "remove", Result: "removed"}},
		Script: []SpecReply{Call("echo", echoHi), Call("lookup", `{}`), Call("remove", `{}`), Text("done")},
	},
	{
		ID: "two-calls-in-one-step",
		Script: []SpecReply{
			{Calls: []SpecCall{{Tool: "echo", Args: `{"message":"a"}`}, {Tool: "echo", Args: `{"message":"b"}`}}},
			Text("done"),
		},
	},
	{
		ID:     "bad-calls",
		Script: []SpecReply{Call("no_such_tool", `{}`), Call("echo", `{"message":`), Text("done")},
	},
	{
		ID:     "step-limit",
		Config: `{"maxSteps": 2}`,
		Script: repeatEcho(4, echoSame),
	},
	{
		ID:     "destructive-call-asks",
		Args:   []string{"--approve", "reversible-auto"},
		Tools:  []SpecTool{{Name: "remove", Result: "removed"}},
		Script: []SpecReply{Call("remove", `{}`), Text("done")},
	},
	{
		ID:     "deny-rule",
		Config: `{"approval": {"mode": "allow", "rules": {"remove": "deny"}}}`,
		Tools:  []SpecTool{{Name: "remove", Result: "removed"}},
		Script: []SpecReply{Call("remove", `{}`), Text("done")},
	},
	{
		ID:     "sub-agent",
		Config: helperConfig,
		Script: []SpecReply{
			Call("echo", echoHi),
			Call("helper", `{"task":"look"}`), Call("echo", echoHi), Text("child done"),
			Text("done"),
		},
	},
	{
		ID:     "fan-out",
		Config: `{"fanOut": [{"name": "ask_all", "description": "ask everyone", "members": [{"name": "rev1", "description": "one"}]}]}`,
		Script: []SpecReply{Call("ask_all", `{"task":"look"}`), Call("echo", echoHi), Text("member done"), Text("done")},
	},
	{
		ID:     "team",
		Config: `{"team": {"start": "triage", "members": [{"name": "triage", "handoffTo": ["specialist"]}, {"name": "specialist"}]}}`,
		// Older bases ask triage again after the transfer.
		Script: []SpecReply{Call("echo", echoHi), Call("transfer_to_specialist", `{}`), Text("specialist answers"), Text("triage answers")},
	},
	{
		// A hash is the first 12 digits of the file's sha256.
		ID:    "files",
		Files: siblingFiles,
		Args:  workspaceArgs,
		Script: []SpecReply{
			Call("read_file", `{"path": "README"}`),
			Call("write_file", `{"path": "new.txt", "content": "one\ntwo\n"}`),
			Call("edit_file", `{"path": "new.txt", "edits": [{"old": "two", "new": "three"}], "expect_hash": "c3f9c8c283a2"}`),
			Call("read_file", `{"path": "new.txt"}`),
			Call("read_file", `{"path": "../sib/note.txt"}`),
			Call("delete_file", `{"path": "new.txt", "expect_hash": "c9b0fb1fa00b"}`),
			Text("done"),
		},
	},
	{
		ID:    "shell",
		Files: map[string]string{"ws/a": "a\n", "ws.json": `{"exec": {"sandbox": "unconfined", "shell": {"rules": [{"prefix": ["cat"], "decision": "allow"}, {"prefix": ["touch"], "decision": "forbidden"}]}}}`},
		Args:  workspaceArgs,
		Script: []SpecReply{
			Call("shell", `{"command": ["cat", "a"]}`),
			Call("shell", `{"command": ["cat", "missing"]}`),
			Call("shell", `{"command": ["touch", "b"]}`),
			Text("done"),
		},
	},
	{
		ID:     "big-result",
		Config: `{"offload": {"thresholdBytes": 100, "previewLen": 20}}`,
		Tools:  []SpecTool{{Name: "page", Result: bigPage, ReadOnly: true}},
		Script: []SpecReply{Call("page", `{}`), Text("done")},
	},
	{
		// The REPL: a fork, a switch back, and each session's own history.
		ID:     "sessions",
		Config: allowConfig,
		Args:   []string{"--session-store", "sqlite://{dir}/session.db", "--session", "first"},
		Stdin:  "one\n/fork second\ntwo\n/resume first\nthree\n",
		Script: []SpecReply{Call("echo", echoHi), Text("a"), Text("b"), Text("c")},
	},
	{
		ID:     "clear",
		Config: allowConfig,
		Stdin:  "one\n/clear\ntwo\n/no-such-command\n",
		Script: []SpecReply{Call("echo", echoHi), Text("a"), Text("b")},
	},
}

var bigPage = strings.Repeat("a line of the page\n", 30)
