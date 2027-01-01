package main

import (
	"encoding/json"
	"os"
	"strings"
)

// claudeCode is Claude Code, through claude -p. It uses the user's own login,
// and so their plan's limits.
type claudeCode struct{ model string }

// claudeTools are the tools that work on a checkout. The default set can also
// search the web, message the user's other sessions and schedule cloud tasks.
const claudeTools = "Agent,Bash,Edit,Glob,Grep,NotebookEdit,Read,Skill,TaskStop,Write"

// command runs Claude Code in its Bash sandbox with the repo's own settings
// and CLAUDE.md, and without the user's settings, plugins or MCP servers.
// Edits and sandboxed commands run without a question. Nobody is there to
// answer one, so Claude Code refuses anything else and lists it at the end.
func (c claudeCode) command(r agentRun) (argv, env []string, err error) {
	var reads []string
	for _, dir := range r.caches {
		// A rule's path starts with // when it is absolute.
		reads = append(reads, "Read(/"+dir+"/**)")
	}
	settings, err := json.Marshal(map[string]any{
		"permissions": map[string]any{"allow": reads},
		"sandbox": map[string]any{
			"enabled": true, "failIfUnavailable": true, "autoAllowBashIfSandboxed": true, "allowUnsandboxedCommands": false,
			"filesystem": map[string]any{"allowWrite": r.caches},
			"network":    map[string]any{"allowLocalBinding": true, "allowedDomains": []string{}},
		},
	})
	if err != nil {
		return nil, nil, err
	}
	argv = []string{"claude", "-p", "--output-format", "stream-json", "--verbose",
		"--setting-sources", "project", "--strict-mcp-config", "--no-session-persistence",
		"--settings", string(settings),
		"--permission-mode", "acceptEdits",
		"--tools", claudeTools,
		// A built-in sub-agent has its own list of tools, with WebFetch in it.
		"--disallowedTools", "WebFetch,WebSearch",
	}
	if c.model != "" {
		argv = append(argv, "--model", c.model)
	}
	// An API key would replace the login. The CLAUDE variables tell a claude
	// that runs inside another one about its parent.
	env = append(environ("ANTHROPIC_", "CLAUDE"), "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	for _, login := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if v := os.Getenv(login); v != "" {
			env = append(env, login+"="+v)
		}
	}
	return append(argv, "--", r.prompt), env, nil
}

// claudeEdits are Claude Code's tools that change a file.
var claudeEdits = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

// read counts Claude Code's messages. One message is one step. The stream
// repeats a message's id for each part of it. Tool calls of its sub-agents
// count in tools, and nowhere else, as with agentchat.
func (claudeCode) read(path string, res *result) error {
	finished, problem := false, ""
	steps := map[string]bool{}
	edits := map[string]bool{}
	files := map[string]*lineSet{}
	calls := 0
	err := eachLine(path, func(line []byte) error {
		var ev struct {
			Type    string `json:"type"`
			Parent  string `json:"parent_tool_use_id"`
			Message struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			IsError bool     `json:"is_error"`
			Result  string   `json:"result"`
			USD     *float64 `json:"total_cost_usd"`
			Usage   struct {
				Input  int `json:"input_tokens"`
				Write  int `json:"cache_creation_input_tokens"`
				Read   int `json:"cache_read_input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
			Denials []struct {
				Tool  string          `json:"tool_name"`
				Input json.RawMessage `json:"tool_input"`
			} `json:"permission_denials"`
		}
		if json.Unmarshal(line, &ev) != nil {
			return nil
		}
		var parts []struct {
			Type   string          `json:"type"`
			ID     string          `json:"id"`
			Name   string          `json:"name"`
			Input  json.RawMessage `json:"input"`
			CallID string          `json:"tool_use_id"`
			Failed bool            `json:"is_error"`
		}
		// A user message's content can also be a plain string.
		json.Unmarshal(ev.Message.Content, &parts)
		switch ev.Type {
		case "assistant":
			if ev.Parent == "" && !steps[ev.Message.ID] {
				steps[ev.Message.ID] = true
				res.Steps++
			}
			for _, p := range parts {
				if p.Type != "tool_use" {
					continue
				}
				res.ToolCalls++
				text := p.Name + " " + string(p.Input)
				if ev.Parent != "" {
					res.look(text)
					continue
				}
				calls++
				res.call(calls, claudeEdits[p.Name], text)
				if claudeEdits[p.Name] && res.FirstEdit == 0 {
					res.FirstEdit = res.Steps
				}
				var in struct {
					Path   string `json:"file_path"`
					Offset int    `json:"offset"`
					Limit  int    `json:"limit"`
					Old    string `json:"old_string"`
					New    string `json:"new_string"`
					Edits  []struct {
						Old string `json:"old_string"`
						New string `json:"new_string"`
					} `json:"edits"`
				}
				json.Unmarshal(p.Input, &in)
				switch p.Name {
				case "Edit", "MultiEdit":
					edits[p.ID] = true
					res.Edits++
					res.EditChars += len(in.Old) + len(in.New)
					for _, e := range in.Edits {
						res.EditChars += len(e.Old) + len(e.New)
					}
				case "Read":
					end := 0
					if in.Limit > 0 {
						end = max(in.Offset, 1) + in.Limit - 1
					}
					if files[in.Path] == nil {
						files[in.Path] = &lineSet{}
					}
					if files[in.Path].add(in.Offset, end) {
						res.Rereads++
					}
				}
			}
		case "user":
			for _, p := range parts {
				if p.Type == "tool_result" && p.Failed && edits[p.CallID] {
					res.FailedEdits++
				}
			}
		case "result":
			finished = !ev.IsError
			problem = ev.Result
			res.USD = ev.USD
			res.InTokens, res.OutTokens = ev.Usage.Input+ev.Usage.Write+ev.Usage.Read, ev.Usage.Output
			for _, d := range ev.Denials {
				res.AskMessages = append(res.AskMessages, strings.TrimSpace(d.Tool+" "+string(d.Input)))
				if d.Tool == "Bash" {
					res.RiskyAsks++
				} else {
					res.OtherAsks++
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return neverStarted(path, finished, problem, res)
}
