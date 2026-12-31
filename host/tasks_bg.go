package host

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// onTaskDetach registers the handle and tells the user their job moved to
// the background.
func (a *App) onTaskDetach(bt *client.BackgroundTask) {
	a.tasks.add(bt)
	a.emit(HostEvent{Kind: HostTaskDetached, Task: snapshotTask(bt)})
}

// onTaskComplete runs on the background poll goroutine. It delivers a
// task.completed event to the event consumer, so the next turn includes the
// result as context and the trigger policy gets a chance to start a
// proactive turn. It then shows the outcome as a transcript line. The line
// comes second, so a caller that sees HostTaskCompleted and then calls
// Settle knows the result has reached the next turn's context. A host that wants "tell
// the user immediately" binds a trigger on task.completed. Nothing is
// hardcoded, so N finishing tasks cannot nag by default.
func (a *App) onTaskComplete(serverID string, bt *client.BackgroundTask) {
	a.tasks.remove(bt.TaskID)
	dt, err := bt.Result()
	payload := map[string]any{"taskId": bt.TaskID, "tool": bt.Tool}
	switch {
	case err != nil:
		payload["error"] = err.Error()
	case dt != nil && dt.Status == core.TaskFailed && dt.Error != nil:
		payload["error"] = dt.Error.Message
	case dt != nil && dt.Result != nil:
		payload["result"] = resultText(dt.Result)
		payload["isError"] = dt.Result.IsError
	}
	raw, _ := json.Marshal(payload)
	ev := agent.IncomingEvent{
		Server: serverID,
		Name:   eventTaskCompleted,
		ID:     bt.TaskID,
		Time:   time.Now(),
		Data:   core.NewRawJSON(raw),
	}
	if err := a.Deliver(context.Background(), ev); err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: fmt.Sprintf("task.completed for %s: %v", bt.TaskID, err)})
	}
	a.emit(HostEvent{Kind: HostTaskCompleted, Task: snapshotTask(bt)})
}

// snapshotTasks lists running background tasks for /tasks.
func (a *App) snapshotTasks() []TaskSnapshot {
	var out []TaskSnapshot
	for _, bt := range a.tasks.all() {
		out = append(out, *snapshotTask(bt))
	}
	return out
}

// cancelTask services "/tasks cancel <id>".
func (a *App) cancelTask(id string) {
	bt := a.tasks.get(id)
	if bt == nil {
		a.emit(HostEvent{Kind: HostMessage, Message: fmt.Sprintf("no running task %q (see /tasks)", id)})
		return
	}
	if err := bt.Cancel(context.Background()); err != nil {
		a.emit(HostEvent{Kind: HostTurnFailed, Err: err.Error()})
	}
}
