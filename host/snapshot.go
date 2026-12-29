package host

import (
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// taskResultMax caps TaskSnapshot.Result in bytes. The event goes to every
// attached client, and the model gets the whole result another way.
const taskResultMax = 4096

// TaskSnapshot is a background task as it was when a HostEvent or a /tasks
// result was made. It doesn't change afterwards, and /tasks gives the
// current state.
type TaskSnapshot struct {
	TaskID    string
	Tool      string
	StartedAt time.Time
	Status    core.TaskStatus
	// Result is the finished task's text result, cut to 4096 bytes with an
	// ellipsis. Empty while the task runs, or when the result has no text.
	Result string `json:",omitempty"`
	// Error says why the task failed. With a Status other than failed, the
	// host lost track of the task, such as when its server went away.
	Error string `json:",omitempty"`
}

// snapshotTask copies bt's current state.
func snapshotTask(bt *client.BackgroundTask) *TaskSnapshot {
	s := &TaskSnapshot{TaskID: bt.TaskID, Tool: bt.Tool, StartedAt: bt.StartedAt, Status: bt.Status()}
	dt, err := bt.Result()
	if dt != nil {
		s.Status = dt.Status
		if dt.Status == core.TaskFailed && dt.Error != nil {
			s.Error = dt.Error.Message
		}
		s.Result = cutText(resultText(dt.Result), taskResultMax)
	}
	if err != nil {
		s.Error = err.Error()
	}
	return s
}

// cutText cuts s to at most n bytes, on a rune boundary, and marks the cut.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ApprovalStatus is the approval gate's state.
type ApprovalStatus struct {
	// Mode is the default mode, by the name /approve takes: allow,
	// reversible-auto, read-only-auto or ask.
	Mode string
}

// health is the failover state for /health, or nil with no backup model.
func (a *App) health() *provider.ProviderHealth {
	if a.failover == nil {
		return nil
	}
	h := a.failover.Health()
	return &h
}

// serverStatusJSON is ServerStatus with its error as text. encoding/json
// writes an error value as {}, and can't read that back.
type serverStatusJSON struct {
	ID       string
	State    client.ConnState
	Err      string `json:",omitempty"`
	Required bool
	CanLogin bool
}

// MarshalJSON writes Err as its message.
func (s ServerStatus) MarshalJSON() ([]byte, error) {
	w := serverStatusJSON{ID: s.ID, State: s.State, Required: s.Required, CanLogin: s.CanLogin}
	if s.Err != nil {
		w.Err = s.Err.Error()
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads what MarshalJSON wrote. Err keeps its message, but not
// the type it had, so errors.As finds nothing in it.
func (s *ServerStatus) UnmarshalJSON(b []byte) error {
	var w serverStatusJSON
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*s = ServerStatus{MemberStatus: client.MemberStatus{ID: w.ID, State: w.State, Required: w.Required}, CanLogin: w.CanLogin}
	if w.Err != "" {
		s.Err = errors.New(w.Err)
	}
	return nil
}
