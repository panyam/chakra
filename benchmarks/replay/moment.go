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

// write is one call to a write tool, and what the tool said.
type write struct {
	Call   agent.ToolCall
	Result string
}

// moment is a saved request whose answer changed a file.
type moment struct {
	surfaces.SavedRequest
	// Before is every write the run made before this request, in order. The
	// request's own history may lack some, since the host compacts it.
	Before []write
	// Answer is the writes in the run's own answer.
	Answer []write
}

// moments finds the requests whose answer called a write tool. The answer is
// in the next request of the same conversation, after the message this one
// ends with.
func moments(reqs []surfaces.SavedRequest) []moment {
	var out []moment
	var before []write
	seen := map[string]bool{}
	for i, r := range reqs {
		for _, w := range writesIn(r.Request.Messages, reqs[i:], seen) {
			before = append(before, w)
		}
		if answer := answerTo(r, reqs[i+1:]); len(answer) > 0 {
			out = append(out, moment{SavedRequest: r, Before: slices.Clone(before), Answer: answer})
		}
	}
	return out
}

// answerTo is the writes in the answer to r, or nil when it made none.
func answerTo(r surfaces.SavedRequest, later []surfaces.SavedRequest) []write {
	// The host ends a late request with a note on the steps left, which is
	// never the same twice.
	msgs := r.Request.Messages
	for len(msgs) > 1 && msgs[len(msgs)-1].Role == agent.RoleSystem {
		msgs = msgs[:len(msgs)-1]
	}
	last := msgs[len(msgs)-1]
	for i, next := range later {
		msgs := next.Request.Messages
		at := slices.IndexFunc(msgs, func(m agent.Message) bool { return sameMessage(m, last) })
		if at < 0 {
			continue
		}
		at += 1 + slices.IndexFunc(msgs[at+1:], func(m agent.Message) bool { return m.Role == agent.RoleAssistant })
		if msgs[at].Role != agent.RoleAssistant {
			continue
		}
		return writesIn(msgs[at:at+1], later[i:], map[string]bool{})
	}
	return nil
}

// sameMessage compares ids, since compaction can shorten a message's text. A
// message without an id is compared by its text.
func sameMessage(a, b agent.Message) bool {
	if a.ID != "" || b.ID != "" {
		return a.ID == b.ID
	}
	return a.Role == b.Role && a.ToolCallID == b.ToolCallID && a.Text == b.Text
}

// writesIn returns the writes in msgs that seen lacks, and adds them to seen.
// A call's result is the first one in reqs, from before any compaction.
func writesIn(msgs []agent.Message, reqs []surfaces.SavedRequest, seen map[string]bool) []write {
	var out []write
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			key := m.ID + "/" + c.ID
			if seen[key] || !slices.Contains(writeTools, c.Name) {
				continue
			}
			seen[key] = true
			out = append(out, write{Call: c, Result: resultOf(c.ID, reqs)})
		}
	}
	return out
}

func resultOf(callID string, reqs []surfaces.SavedRequest) string {
	for _, r := range reqs {
		for _, m := range r.Request.Messages {
			if m.Role == agent.RoleTool && m.ToolCallID == callID {
				return m.Text
			}
		}
	}
	return ""
}

// scratch is a copy of the repo as it was at one moment.
type scratch struct {
	dir string
	// oldRoot is where the repo was in the saved run, for calls that gave an
	// absolute path.
	oldRoot string
}

// newScratch clones repo at base into dir, then makes the run's
// earlier edits again. It fails when a call no longer returns what it did in the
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
	src, err := s.source(m.Request.Tools)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	for i, w := range m.Before {
		if err := s.same(ctx, src, w); err != nil {
			return nil, fmt.Errorf("the run's edit %d of %d: %w", i+1, len(m.Before), err)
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
	for _, w := range m.Answer {
		if err := s.same(ctx, src, w); err != nil {
			return nil, fmt.Errorf("the run's own answer: %w", err)
		}
	}
	return s, nil
}

// same runs w again and compares what it returns with what the run got. The first
// two lines have the file's hash, so equal text means equal files.
func (s *scratch) same(ctx context.Context, src *files.Source, w write) error {
	now, _ := s.call(ctx, src, w.Call)
	was := s.move(w.Result)
	lines := strings.SplitN(now, "\n", 3)
	if head := strings.Join(lines[:min(2, len(lines))], "\n"); !strings.Contains(was, head) {
		return fmt.Errorf("%s returned %q, and %q in the run", w.Call.Name, clip(now), clip(was))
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
