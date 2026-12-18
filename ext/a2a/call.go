package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

var _ agent.ToolSource = (*Agent)(nil)

// cancelGrace bounds the CancelTask request sent after a timeout.
const cancelGrace = 10 * time.Second

// Call sends the task to the remote agent and waits for the task to end.
//
// The remote agent gets the task text, and the task id when the parent
// answers a question. Nothing else from the parent crosses: no history, no
// memory, and no context id from an earlier call.
//
// The call counts against the sub-agent depth cap and the call budget, through
// agent.EnterSubAgent. Each way the task can end comes back as its own result:
//   - completed: the remote agent's text, from its artifacts or else its final message.
//   - input-required: the question, the task id, and how to answer. IsError is false.
//   - auth-required, rejected, canceled, failed: an IsError result naming the state.
//   - Timeout: the task is canceled, and an IsError result says so.
//
// Only an unknown tool name is a dispatch error.
func (a *Agent) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if name != a.def.Name {
		return nil, fmt.Errorf("%w: %q", agent.ErrUnknownTool, name)
	}
	var in callArgs
	raw, _ := json.Marshal(args)
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Task) == "" {
		return errorResult(fmt.Sprintf("remote agent %q requires a non-empty 'task'", name)), nil
	}
	ctx, err := agent.EnterSubAgent(ctx, name, a.cfg.MaxDepth)
	if err != nil {
		return errorResult(err.Error()), nil
	}
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	msg := spec.NewMessage(spec.MessageRoleUser, spec.NewTextPart(in.Task))
	msg.TaskID = spec.TaskID(in.TaskID)
	res, err := a.client.SendMessage(ctx, &spec.SendMessageRequest{
		Message: msg,
		Config:  &spec.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errorResult(fmt.Sprintf("remote agent %q timed out after %s", name, a.cfg.Timeout)), nil
		}
		return errorResult(fmt.Sprintf("remote agent %q: send failed: %v", name, err)), nil
	}
	var task *spec.Task
	switch r := res.(type) {
	case *spec.Message:
		return textResult(partsText(r.Parts)), nil
	case *spec.Task:
		task = r
	default:
		return errorResult(fmt.Sprintf("remote agent %q: unexpected reply %T", name, res)), nil
	}

	// An answer to a waiting task can come back before the remote agent has
	// read it, still showing the old question. Keep polling until the status
	// changes.
	stale := ""
	if in.TaskID != "" && waiting(task.Status.State) {
		stale = statusKey(task)
	}
	for !stopped(task.Status.State) || (stale != "" && statusKey(task) == stale) {
		select {
		case <-ctx.Done():
			return a.timedOut(ctx, name, task.ID), nil
		case <-time.After(a.cfg.PollInterval):
		}
		next, err := a.client.GetTask(ctx, &spec.GetTaskRequest{ID: task.ID})
		if err != nil {
			if ctx.Err() != nil {
				return a.timedOut(ctx, name, task.ID), nil
			}
			return errorResult(fmt.Sprintf("remote agent %q: get task %s: %v", name, task.ID, err)), nil
		}
		task = next
	}
	return outcome(name, task), nil
}

// timedOut cancels the remote task, then reports the timeout. The cancel
// request gets its own short deadline, because ctx has already expired.
func (a *Agent) timedOut(ctx context.Context, name string, id spec.TaskID) *core.ToolResult {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelGrace)
	defer cancel()
	note := "task canceled"
	if _, err := a.client.CancelTask(cctx, &spec.CancelTaskRequest{ID: id}); err != nil {
		note = fmt.Sprintf("cancel failed: %v", err)
	}
	return errorResult(fmt.Sprintf("remote agent %q timed out after %s; task %s: %s", name, a.cfg.Timeout, id, note))
}

// stopped reports whether the task needs nothing more from the remote side.
// That covers the terminal states and the two that wait on the caller.
func stopped(s spec.TaskState) bool {
	switch s {
	case spec.TaskStateCompleted, spec.TaskStateFailed, spec.TaskStateCanceled,
		spec.TaskStateRejected, spec.TaskStateInputRequired, spec.TaskStateAuthRequired:
		return true
	}
	return false
}

// waiting reports the two states that wait on the caller.
func waiting(s spec.TaskState) bool {
	return s == spec.TaskStateInputRequired || s == spec.TaskStateAuthRequired
}

// statusKey identifies one status of a task: its state, its message id and
// its timestamp. Empty when the status has neither an id nor a timestamp.
func statusKey(t *spec.Task) string {
	id, ts := "", ""
	if t.Status.Message != nil {
		id = t.Status.Message.ID
	}
	if t.Status.Timestamp != nil {
		ts = t.Status.Timestamp.String()
	}
	if id == "" && ts == "" {
		return ""
	}
	return string(t.Status.State) + "|" + id + "|" + ts
}

// outcome turns a stopped task into the parent model's tool result.
func outcome(name string, t *spec.Task) *core.ToolResult {
	said := ""
	if t.Status.Message != nil {
		said = partsText(t.Status.Message.Parts)
	}
	switch t.Status.State {
	case spec.TaskStateCompleted:
		var parts []string
		for _, art := range t.Artifacts {
			if s := partsText(art.Parts); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			return textResult(said)
		}
		return textResult(strings.Join(parts, "\n"))
	case spec.TaskStateInputRequired:
		return textResult(fmt.Sprintf("remote agent %q needs more input on task %s: %s\nTo answer, call %s again with task_id %q and the answer as task.",
			name, t.ID, said, name, t.ID))
	case spec.TaskStateAuthRequired:
		return errorResult(withSaid(fmt.Sprintf("remote agent %q needs authorization for task %s", name, t.ID), said))
	case spec.TaskStateRejected:
		return errorResult(withSaid(fmt.Sprintf("remote agent %q rejected task %s", name, t.ID), said))
	case spec.TaskStateCanceled:
		return errorResult(withSaid(fmt.Sprintf("remote agent %q canceled task %s", name, t.ID), said))
	default:
		return errorResult(withSaid(fmt.Sprintf("remote agent %q failed task %s", name, t.ID), said))
	}
}

func withSaid(s, said string) string {
	if said == "" {
		return s
	}
	return s + ": " + said
}

// partsText joins the text parts. Other part kinds (files, data) are dropped.
func partsText(parts spec.ContentParts) string {
	var out []string
	for _, p := range parts {
		if s := p.Text(); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

func textResult(s string) *core.ToolResult {
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
}

func errorResult(s string) *core.ToolResult {
	return &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: s}}}
}
