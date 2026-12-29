package host

// Activity is what a session is doing right now, for a list of sessions.
type Activity string

const (
	// ActivityIdle means no turn is running and nothing is waiting for an
	// answer.
	ActivityIdle Activity = "idle"
	// ActivityRunning means a turn is running.
	ActivityRunning Activity = "running"
	// ActivityWaiting means the session asked a person something, such as to
	// approve a tool call, and nobody has answered (see RespondToAsk).
	ActivityWaiting Activity = "waiting"
)

// Activity returns what the session is doing. It never waits for a running
// turn, so an Observer or a list of many sessions can call it. A question can
// also come from outside a turn, for example from a background task, and the
// session is then ActivityWaiting with no turn running.
func (a *App) Activity() Activity {
	switch {
	case a.asks.Load() > 0:
		return ActivityWaiting
	case a.turns.current() != "":
		return ActivityRunning
	}
	return ActivityIdle
}
