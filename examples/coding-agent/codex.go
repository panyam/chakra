package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// codex is OpenAI's Codex CLI, through codex exec. It bills OPENAI_API_KEY,
// whatever login the user's own Codex has.
type codex struct{ model string }

// codexPrices are dollars per million tokens: input, cached input, output.
// They match benchmarks/exec-arms/agentchat.json.
var codexPrices = map[string][3]float64{"gpt-5.5": {5, 0.5, 30}}

// command runs Codex in its own sandbox with a new CODEX_HOME, so the user's
// config, instructions and skills stay out of the run, and the run adds
// nothing to them.
//
// Codex's sandbox blocks local ports unless it allows all network access, and
// many of this repo's tests start a local server. So network access is on, and
// a proxy that isn't there stops what leaves the machine.
func (c codex) command(r agentRun) (argv, env []string, err error) {
	home, err := filepath.Abs(filepath.Join(r.dir, "codex-home"))
	if err != nil {
		return nil, nil, err
	}
	// Codex won't start without it.
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, nil, err
	}
	set := make([]string, len(offline))
	for i, kv := range offline {
		name, v, _ := strings.Cut(kv, "=")
		set[i] = name + "=" + quote(v)
	}
	roots := make([]string, len(r.caches))
	for i, dir := range r.caches {
		roots[i] = quote(dir)
	}
	argv = []string{"codex", "exec", "--json", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check",
		"--model", c.model,
		"--sandbox", "workspace-write",
		"-c", "sandbox_workspace_write.network_access=true",
		"-c", "sandbox_workspace_write.writable_roots=[" + strings.Join(roots, ",") + "]",
		"-c", "shell_environment_policy.set={" + strings.Join(set, ",") + "}",
		// Keep CODEX_API_KEY from the commands.
		"-c", "shell_environment_policy.ignore_default_excludes=false",
		"-c", `web_search="disabled"`,
		r.prompt,
	}
	env = append(environ("OPENAI_", "CODEX_"), "CODEX_API_KEY="+os.Getenv("OPENAI_API_KEY"), "CODEX_HOME="+home)
	return argv, env, nil
}

// quote writes s as a TOML string. A JSON string is one.
func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// read counts Codex's events. They have no steps, no refused commands and no
// edit text. A file changed by a shell command isn't an edit here, and the
// diff still has it.
func (c codex) read(path string, res *result) error {
	res.Unreported = []string{"risky_asks", "other_asks", "steps", "rereads", "edit_chars"}
	finished, problem := false, ""
	err := eachLine(path, func(line []byte) error {
		var ev struct {
			Type string `json:"type"`
			Item struct {
				Type    string          `json:"type"`
				Status  string          `json:"status"`
				Command string          `json:"command"`
				Query   string          `json:"query"`
				Changes json.RawMessage `json:"changes"`
				Message string          `json:"message"`
			} `json:"item"`
			Usage struct {
				Input  int `json:"input_tokens"`
				Cached int `json:"cached_input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"usage"`
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &ev) != nil {
			return nil
		}
		switch ev.Type {
		case "error":
			problem = ev.Message
		case "turn.failed":
			problem = ev.Error.Message
		case "turn.completed":
			finished = true
			res.InTokens, res.OutTokens = ev.Usage.Input, ev.Usage.Output
			if p, ok := codexPrices[c.model]; ok {
				usd := (float64(ev.Usage.Input-ev.Usage.Cached)*p[0] + float64(ev.Usage.Cached)*p[1] + float64(ev.Usage.Output)*p[2]) / 1e6
				res.USD = &usd
			}
		case "item.completed":
			it := ev.Item
			switch it.Type {
			case "command_execution", "file_change", "mcp_tool_call", "web_search":
				res.ToolCalls++
			default:
				return nil
			}
			edit := it.Type == "file_change"
			if edit {
				res.Edits++
				if it.Status != "completed" {
					res.FailedEdits++
				}
			}
			res.call(res.ToolCalls, edit, strings.TrimSpace(it.Type+" "+it.Command+it.Query+string(it.Changes)))
		}
		return nil
	})
	if err != nil {
		return err
	}
	return neverStarted(path, finished, problem, res)
}

// neverStarted fails a run that ended before the agent did anything, such as
// one with a bad key. A run that stopped partway still gets a grade.
func neverStarted(path string, finished bool, problem string, res *result) error {
	if finished || res.ToolCalls > 0 {
		return nil
	}
	return fmt.Errorf("%s has no finished run (%s); see exec.stderr beside it", path, strings.TrimSpace(problem))
}
