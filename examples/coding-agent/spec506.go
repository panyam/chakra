package main

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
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

// reachFolders are the folders the fuzzer uses. ws is the workspace. sib/in
// is inside sib, so adding sib reaches it, and adding it doesn't reach sib.
// sibling starts with sib's name and isn't inside it.
var reachFolders = []string{"ws", "sib", "sib/in", "sibling", "far"}

// reachCall is call n of a script: a read, a write or a touch in folder.
func reachCall(kind, n int, folder string) SpecReply {
	switch kind {
	case 0:
		return Call("read_file", fmt.Sprintf(`{"path": "{dir}/%s/note.txt"}`, folder))
	case 1:
		return Call("write_file", fmt.Sprintf(`{"path": "{dir}/%s/made%d", "content": "x"}`, folder, n))
	}
	return Call("shell", fmt.Sprintf(`{"command": ["touch", "made%d"], "workdir": "{dir}/%s"}`, n, folder))
}

type reach struct {
	tool, folder string
	want         bool
}

var folderArg = regexp.MustCompile(`"\{dir\}/([^"]*?)(/note\.txt|/made\d+)?"`)

// reachable is the reference model for /add-dir: whether each call works. It
// does when its folder is the workspace, or an added folder, or inside one.
func reachable(in input) []reach {
	roots := []string{"ws"}
	lines := strings.Split(strings.TrimSpace(in.Stdin), "\n")
	turn := func() {
		for len(lines) > 0 {
			line := lines[0]
			lines = lines[1:]
			dir, ok := strings.CutPrefix(line, "/add-dir {dir}/")
			if !ok {
				return
			}
			roots = append(roots, dir)
		}
	}
	turn()
	var out []reach
	for _, rep := range in.Script {
		if len(rep.Calls) == 0 {
			turn()
			continue
		}
		c := reach{tool: rep.Calls[0].Tool, folder: folderArg.FindStringSubmatch(rep.Calls[0].Args)[1]}
		c.want = slices.ContainsFunc(roots, func(r string) bool { return c.folder == r || strings.HasPrefix(c.folder, r+"/") })
		out = append(out, c)
	}
	return out
}

var spec506 = Spec{
	Issue: 506,
	// Base answers /add-dir with an unknown-command error, and tells no
	// server that the roots changed.
	Changes: []string{"output", "mcp.notifications/roots/list_changed method"},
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
	Fuzz: []Fuzz{
		{
			// The user adds random folders between turns. In each turn the model
			// reads, writes or runs touch in random folders.
			ID: "reach",
			Gen: func(rng *rand.Rand) input {
				in := input{Config: allowConfig, Files: map[string]string{"ws/note.txt": "readable\n", "ws.json": siblingFiles["ws.json"]}, Args: workspaceArgs}
				for _, f := range reachFolders {
					in.Files[f+"/note.txt"] = "readable\n"
				}
				n := 0
				for range rng.IntN(3) + 1 {
					if rng.IntN(4) > 0 {
						in.Stdin += "/add-dir {dir}/" + reachFolders[1+rng.IntN(len(reachFolders)-1)] + "\n"
					}
					in.Stdin += "go\n"
					for range rng.IntN(3) + 1 {
						n++
						in.Script = append(in.Script, reachCall(rng.IntN(3), n, reachFolders[rng.IntN(len(reachFolders))]))
					}
					in.Script = append(in.Script, Text("done"))
				}
				return in
			},
			Check: func(in input, r Run) error {
				calls := reachable(in)
				var res []string
				if len(r.Requests) > 0 {
					res = r.Requests[len(r.Requests)-1].ToolResults
				}
				if len(res) != len(calls) {
					return fmt.Errorf("%d tool results for %d calls", len(res), len(calls))
				}
				for i, c := range calls {
					ok := r.Exists(fmt.Sprintf("%s/made%d", c.folder, i+1))
					if c.tool == "read_file" {
						ok = strings.Contains(res[i], "readable")
					}
					if ok != c.want {
						return fmt.Errorf("call %d, %s in %s: worked %v, want %v: %s", i+1, c.tool, c.folder, ok, c.want, firstLine(res[i]))
					}
				}
				return nil
			},
		},
	},
}
