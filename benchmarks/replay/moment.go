package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

// writeTools are the tools a replay can grade. It runs them on a scratch copy
// of the repo, and runs no other tool.
var writeTools = []string{"edit_file", files.PatchTool, "write_file", "delete_file"}

// moment is a saved request whose answer changed a file, with the answer and
// what the tools said.
type moment struct {
	surfaces.SavedRequest
	// Calls is the first answer's calls to writeTools, and Results what each
	// one returned.
	Calls   []agent.ToolCall
	Results []string
}

// moments finds the requests whose answer called a write tool. The answer is
// in the next request that continues the same conversation.
func moments(reqs []surfaces.SavedRequest) []moment {
	var out []moment
	for i, r := range reqs {
		for _, next := range reqs[i+1:] {
			if !continues(r.Request.Messages, next.Request.Messages) {
				continue
			}
			m := moment{SavedRequest: r}
			m.Calls, m.Results = writesIn(next.Request.Messages[len(r.Request.Messages):], 1)
			if len(m.Calls) > 0 {
				out = append(out, m)
			}
			break
		}
	}
	return out
}

// continues reports whether next is the conversation msgs with more after it.
func continues(msgs, next []agent.Message) bool {
	if len(next) <= len(msgs) {
		return false
	}
	return slices.EqualFunc(msgs, next[:len(msgs)], func(a, b agent.Message) bool {
		return a.Role == b.Role && a.Text == b.Text && a.ToolCallID == b.ToolCallID && len(a.ToolCalls) == len(b.ToolCalls)
	})
}

// writesIn returns the write calls of the first answers assistant messages
// in msgs, or of all of them when answers is 0, and each call's result.
func writesIn(msgs []agent.Message, answers int) (calls []agent.ToolCall, results []string) {
	byID := map[string]string{}
	for _, m := range msgs {
		if m.Role == agent.RoleTool {
			byID[m.ToolCallID] = m.Text
		}
	}
	seen := 0
	for _, m := range msgs {
		if m.Role != agent.RoleAssistant {
			continue
		}
		if seen++; answers > 0 && seen > answers {
			break
		}
		for _, c := range m.ToolCalls {
			if slices.Contains(writeTools, c.Name) {
				calls = append(calls, c)
				results = append(results, byID[c.ID])
			}
		}
	}
	return calls, results
}

// scratch is a copy of the repo as it was at one moment.
type scratch struct {
	dir string
	// oldRoot is where the repo was in the saved run, for calls that gave an
	// absolute path.
	oldRoot string
}

// newScratch clones repo at base into dir, then makes the edits in m's
// history again. It fails when a call no longer returns what it did in the
// run. That happens when a shell command changed the files in between, and
// then no answer can be graded.
func newScratch(ctx context.Context, repo, base, oldRoot, dir string, m moment) (*scratch, error) {
	s := &scratch{dir: dir, oldRoot: oldRoot}
	if err := git(ctx, ".", "clone", "-q", "--shared", "--no-checkout", repo, dir); err != nil {
		return nil, err
	}
	if err := git(ctx, dir, "checkout", "-q", "--detach", base); err != nil {
		return nil, err
	}
	calls, results := writesIn(m.Request.Messages, 0)
	src, err := s.source(m.Request.Tools)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	for i, c := range calls {
		if err := s.same(ctx, src, c, results[i]); err != nil {
			return nil, fmt.Errorf("the history's edit %d of %d: %w", i+1, len(calls), err)
		}
	}
	if err := git(ctx, dir, "add", "-A", "-f"); err != nil {
		return nil, err
	}
	if err := git(ctx, dir, "-c", "user.name=replay", "-c", "user.email=replay@example.com", "-c", "commit.gpgsign=false",
		"commit", "-q", "--no-verify", "--allow-empty", "-m", "the files at the moment"); err != nil {
		return nil, err
	}
	// The moment's own calls check the copy too. They catch a file that a
	// shell command changed and no edit touched until now.
	defer s.reset(ctx)
	for i, c := range m.Calls {
		if err := s.same(ctx, src, c, m.Results[i]); err != nil {
			return nil, fmt.Errorf("the run's own answer: %w", err)
		}
	}
	return s, nil
}

// same runs c and compares what it returns with what the run got. The first
// two lines have the file's hash, so equal text means equal files.
func (s *scratch) same(ctx context.Context, src *files.Source, c agent.ToolCall, was string) error {
	now, _ := s.call(ctx, src, c)
	was = s.move(was)
	lines := strings.SplitN(now, "\n", 3)
	if head := strings.Join(lines[:min(2, len(lines))], "\n"); !strings.Contains(was, head) {
		return fmt.Errorf("%s returned %q, and %q in the run", c.Name, clip(now), clip(was))
	}
	return nil
}

// invalidArgs is the key agent.ToolCallArgsFromJSON puts a model's text under
// when it isn't JSON.
const invalidArgs = "__invalid_arguments"

// call runs one write tool, and returns its text and whether it was refused.
func (s *scratch) call(ctx context.Context, src *files.Source, c agent.ToolCall) (text string, refused bool) {
	var args map[string]any
	if err := json.Unmarshal([]byte(s.move(string(c.Args.Raw()))), &args); err != nil {
		return "the arguments are not a JSON object", true
	}
	// The Runner answers such a call itself, in these words.
	if _, bad := args[invalidArgs]; bad {
		return "invalid arguments: the model emitted arguments that are not valid JSON", true
	}
	res, err := src.Call(ctx, c.Name, args)
	if err != nil {
		return err.Error(), true
	}
	return resultText(res), res.IsError
}

// move puts the scratch copy's path where text has the saved run's.
func (s *scratch) move(text string) string {
	if s.oldRoot == "" {
		return text
	}
	return strings.ReplaceAll(text, s.oldRoot, s.dir)
}

// source serves the write tools on the copy, with the edit_file that tools
// offers.
func (s *scratch) source(tools []core.ToolDef) (*files.Source, error) {
	edit := []string{"edit_file", files.PatchTool}
	if takesRanges(tools) {
		edit[0] = files.EditRanges
	}
	return files.NewSource(files.Config{Roots: []string{s.dir}, EditTools: edit})
}

func takesRanges(tools []core.ToolDef) bool {
	for _, d := range tools {
		if d.Name == "edit_file" {
			b, _ := json.Marshal(d.InputSchema)
			return strings.Contains(string(b), `"from"`)
		}
	}
	return false
}

// reset puts the files back as they were at the moment.
func (s *scratch) reset(ctx context.Context) error {
	return errors.Join(git(ctx, s.dir, "reset", "-q", "--hard"), git(ctx, s.dir, "clean", "-fdxq"))
}

func git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func resultText(res *core.ToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 160 {
		return string(r[:160]) + "..."
	}
	return s
}
