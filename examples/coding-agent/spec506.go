package main

import (
	"fmt"
	"strings"
)

// #506: /add-dir adds a workspace root during a session.

const (
	q506Command = "A `/add-dir <path>` command (agentchat, agentweb) that adds a root for the session, through `SetRoots`, and widens `ext/files` and `ext/exec` to match."
	q506All     = "A real `/add-dir` should widen all three together."
	q506Limit   = "The capability limit stays: a host started with no roots can't declare roots or file inputs later."
)

const allowConfig = `{"approval": {"mode": "allow"}}`

// siblingFiles is a workspace, and two folders beside it that aren't in it.
var siblingFiles = map[string]string{
	"ws/README":    "the workspace\n",
	"sib/note.txt": "from the sibling\n",
	"far/note.txt": "from far away\n",
	"ws.json":      `{"exec": {"sandbox": "unconfined", "shell": {"rules": [{"prefix": ["touch"], "decision": "allow"}]}}}`,
}

// rootsChanges counts the times agentchat told the server its roots changed.
func rootsChanges(r Run) int {
	n := 0
	for _, m := range r.MCP {
		if m.Method == "notifications/roots/list_changed" {
			n++
		}
	}
	return n
}

var spec506 = Spec{
	Issue: 506,
	Cases: []Case{
		{
			ID:     "add-dir-lets-files-read",
			Source: Issue(q506Command),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Call("read_file", `{"path": "{dir}/sib/note.txt"}`), Text("done")},
			Check: func(r Run) error {
				if got := r.LastResult(); !strings.Contains(got, "from the sibling") {
					return fmt.Errorf("read_file in the added folder gave %q", got)
				}
				return nil
			},
		},
		{
			ID:     "add-dir-lets-files-write",
			Source: Issue(q506Command),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Call("write_file", `{"path": "{dir}/sib/new.txt", "content": "hello\n"}`), Text("done")},
			Check: func(r Run) error {
				if !r.Exists("sib/new.txt") {
					return fmt.Errorf("write_file in the added folder wrote nothing: %q", r.LastResult())
				}
				return nil
			},
		},
		{
			ID:     "add-dir-lets-shell-run-there",
			Source: Issue(q506Command),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Call("shell", `{"command": ["touch", "made"], "workdir": "{dir}/sib"}`), Text("done")},
			Check: func(r Run) error {
				if !r.Exists("sib/made") {
					return fmt.Errorf("the shell didn't run in the added folder: %q", r.LastResult())
				}
				return nil
			},
		},
		{
			ID:     "add-dir-tells-servers",
			Source: Issue(q506All),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Text("done")},
			Check: func(r Run) error {
				if rootsChanges(r) == 0 {
					return fmt.Errorf("the server got no roots/list_changed notification")
				}
				return nil
			},
		},
		{
			ID:     "sibling-refused-without-add-dir",
			Source: Guard("The file tools are confined to the roots, and nobody added this folder."),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "go\n",
			Script: []SpecReply{Call("read_file", `{"path": "{dir}/sib/note.txt"}`), Text("done")},
			Check: func(r Run) error {
				if got := r.LastResult(); got == "" || strings.Contains(got, "from the sibling") {
					return fmt.Errorf("read_file outside the roots gave %q, want a refusal", got)
				}
				return nil
			},
		},
		{
			ID:     "add-dir-widens-only-that-folder",
			Source: Guard("Adding sib says nothing about far, a folder beside it."),
			Config: allowConfig,
			Files:  siblingFiles,
			Args:   workspaceArgs,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Call("read_file", `{"path": "{dir}/far/note.txt"}`), Text("done")},
			Check: func(r Run) error {
				if got := r.LastResult(); got == "" || strings.Contains(got, "from far away") {
					return fmt.Errorf("read_file in a folder nobody added gave %q, want a refusal", got)
				}
				return nil
			},
		},
		{
			ID:     "no-roots-stays-no-roots",
			Source: Guard(q506Limit),
			Config: allowConfig,
			Files:  siblingFiles,
			Stdin:  "/add-dir {dir}/sib\ngo\n",
			Script: []SpecReply{Text("done")},
			Check: func(r Run) error {
				if n := rootsChanges(r); n > 0 {
					return fmt.Errorf("a host with no roots told the server its roots changed")
				}
				if len(r.Requests) != 1 {
					return fmt.Errorf("%d model requests after the refused command, want 1", len(r.Requests))
				}
				return nil
			},
		},
	},
}
