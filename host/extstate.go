package host

import (
	"context"
	"errors"
	"fmt"

	agent "github.com/panyam/chakra"
)

// ErrTurnRunning is returned by a command that can't run during a turn.
var ErrTurnRunning = errors.New("a turn is running; wait for it to end, or stop it first")

// LabelExtensionPrefix starts the run labels where extensions save state (see
// RunStateUser). The host owns them, and a server must not let a client write
// one.
const LabelExtensionPrefix = "ext."

// RunStateUser is an optional interface an Extension implements to save state
// with the session from a command, such as the files a user locked. The host
// calls UseRunState once, while applying extensions and before any turn. The
// extension reads the state back from RestoreRun, so it implements RunRestorer
// too.
//
// State that changes during a turn belongs in the turn's events instead, as
// slots do.
type RunStateUser interface {
	UseRunState(*RunState)
}

// RunState saves one extension's state with the session's run. A fork copies
// it, and deleting the run deletes it. The model never sees it.
type RunState struct {
	app  *App
	name string
}

func (s *RunState) label() string { return LabelExtensionPrefix + s.name }

// Update saves the value that change returns. The value should be short, since
// listing sessions loads every session's values. Change puts anything large in
// the run's blobs and returns the hash. An empty value removes the state.
//
// Update returns ErrTurnRunning during a turn, without calling change. So
// change may also set the extension's own copy, and no turn sees it half done.
// It creates the run if the session has none yet. Without a RunStore, change
// still runs, and the state is gone when the App closes.
func (s *RunState) Update(ctx context.Context, change func(agent.RunBlobs) (string, error)) error {
	a := s.app
	if !a.turnMu.TryLock() {
		return ErrTurnRunning
	}
	defer a.turnMu.Unlock()
	if a.session.store != nil {
		if err := a.ensureRunLocked(ctx); err != nil {
			return err
		}
	}
	value, err := change(a.blobs(ctx))
	if err != nil || a.session.store == nil {
		return err
	}
	resp, err := a.session.store.SetRunLabels(ctx, agent.SetRunLabelsRequest{
		RunID: a.session.runID, Labels: map[string]string{s.label(): value},
	})
	if err != nil {
		return fmt.Errorf("host: saving %s: %w", s.name, err)
	}
	if !resp.Found {
		return fmt.Errorf("host: saving %s: run %q disappeared from the store", s.name, a.session.runID)
	}
	return nil
}

// Value is the state saved in run, or "" when there is none. RestoreRun calls
// it with the run it gets.
func (s *RunState) Value(run agent.Run) string { return run.Labels[s.label()] }

// Blobs is where the active run keeps large values. RestoreRun can read from
// it.
func (s *RunState) Blobs(ctx context.Context) agent.RunBlobs { return s.app.blobs(ctx) }
