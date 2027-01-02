package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// agentchat is chakra's own agent, through agentchat exec.
type agentchat struct{}

func (agentchat) command(r agentRun) (argv, env []string, err error) {
	argv = []string{r.agentchat, "exec",
		"--config", r.tasks.path(r.tasks.Config),
		"--workspace", r.tree,
		"--workspace-config", r.tasks.path(r.tasks.Workspace),
		"--preset", r.preset,
		"--checkpoint-store", filepath.Join(r.dir, "checkpoints"),
		"--approve", "reversible-auto",
		"--json",
		"--prompt", r.prompt,
	}
	if r.active != "" {
		argv = append(argv, "--active", r.active)
	}
	if r.saveRequests {
		argv = append(argv, "--save-requests", filepath.Join(r.dir, "requests"))
	}
	return argv, nil, nil
}

// sentBack matches the message of a practice that refused an answer.
var sentBack = regexp.MustCompile(`^\[([^\]]+)\] failed \(\d+ of \d+\)`)

// read fills res from exec's JSON lines: the summary frame's
// totals, and one ask for each ask-denied frame.
func (agentchat) read(path string, res *result) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	sawSummary := false
	calls, firstBack := 0, 0
	read := map[string]*lineSet{}
	res.Tools = toolCounts{}
	for sc.Scan() {
		var fr struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &fr) != nil {
			continue
		}
		switch fr.Kind {
		case "runner-event":
			var p struct {
				RunnerEvent struct {
					Kind     string `json:"kind"`
					Step     int    `json:"step"`
					ToolCall *struct {
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"toolCall"`
					ToolResult struct {
						IsError bool `json:"isError"`
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"toolResult"`
					Error  string `json:"error"`
					Reason string `json:"reason"`
				}
			}
			json.Unmarshal(fr.Payload, &p)
			ev := p.RunnerEvent
			var args struct {
				Path      string `json:"path"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
				Edits     any    `json:"edits"`
				Input     string `json:"input"`
			}
			if ev.ToolCall != nil {
				json.Unmarshal(ev.ToolCall.Args, &args)
				text := ev.Error + ev.Reason
				for _, c := range ev.ToolResult.Content {
					text += c.Text
				}
				res.Tools.add(ev.Kind, ev.ToolCall.Name, text, ev.ToolResult.IsError)
			}
			// A run that hits the step limit has no TurnResult, so its
			// summary says 0 steps. The events still say how far it got.
			res.Steps = max(res.Steps, ev.Step)
			if ev.Kind == "tool-end" && ev.ToolCall != nil && (ev.ToolCall.Name == "edit_file" || ev.ToolCall.Name == "apply_patch") {
				res.Edits++
				if ev.ToolResult.IsError {
					res.FailedEdits++
				}
				res.EditChars += textLen(args.Edits) + len(args.Input)
			}
			if ev.Kind == "turn-continued" {
				// A practice's refusal starts with its name in brackets.
				if m := sentBack.FindStringSubmatch(ev.Reason); m != nil {
					if res.Practices == nil {
						res.Practices, firstBack = map[string]int{}, ev.Step
					}
					res.Practices[m[1]]++
				}
			}
			if ev.Kind == "compaction" {
				res.Compactions++
			}
			if ev.Kind != "tool-begin" || ev.ToolCall == nil {
				continue
			}
			calls++
			res.call(calls, editTools[ev.ToolCall.Name], ev.ToolCall.Name+" "+string(ev.ToolCall.Args))
			switch name := ev.ToolCall.Name; {
			case editTools[name] && res.FirstEdit == 0:
				res.FirstEdit = ev.Step
			case name == "read_file":
				seen := read[args.Path]
				if seen == nil {
					seen = &lineSet{}
					read[args.Path] = seen
				}
				if seen.add(args.StartLine, args.EndLine) {
					res.Rereads++
					if res.Compactions > 0 {
						res.LostRereads++
					}
				}
			}
		case "ask-denied":
			var a struct {
				Message string `json:"message"`
			}
			json.Unmarshal(fr.Payload, &a)
			res.AskMessages = append(res.AskMessages, a.Message)
			if riskyAsk(a.Message) {
				res.RiskyAsks++
			} else {
				res.OtherAsks++
			}
		case "summary":
			var s struct {
				ToolCalls  int      `json:"toolCalls"`
				Steps      int      `json:"steps"`
				USD        *float64 `json:"usd"`
				ExitCode   int      `json:"exitCode"`
				Unverified []string `json:"unverified"`
				Usage      struct {
					InputTokens  int `json:"inputTokens"`
					OutputTokens int `json:"outputTokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(fr.Payload, &s); err != nil {
				return err
			}
			res.ToolCalls, res.USD, res.ExitCode = s.ToolCalls, s.USD, s.ExitCode
			res.Steps = max(res.Steps, s.Steps)
			res.InTokens, res.OutTokens = s.Usage.InputTokens, s.Usage.OutputTokens
			res.Unverified = s.Unverified
			sawSummary = true
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if firstBack > 0 {
		res.PracticeSteps = res.Steps - firstBack
	}
	if !sawSummary {
		return fmt.Errorf("%s has no summary frame; see exec.stderr beside it", path)
	}
	return nil
}

// textLen adds up the strings in a decoded JSON value, without its keys.
func textLen(v any) int {
	n := 0
	switch v := v.(type) {
	case string:
		n = len(v)
	case []any:
		for _, e := range v {
			n += textLen(e)
		}
	case map[string]any:
		for _, e := range v {
			n += textLen(e)
		}
	}
	return n
}

// riskyAsk reports whether an approval prompt is about a shell command.
// The shell tool's prompts start "Run in the" or "Run OUTSIDE the". When
// the shell can't read the call's arguments, such as a command sent as a
// string instead of an array, the gate's generic prompt asks instead.
func riskyAsk(message string) bool {
	return strings.HasPrefix(message, "Run in the ") || strings.HasPrefix(message, "Run OUTSIDE the ") ||
		strings.HasPrefix(message, `Allow tool call "shell" `)
}
