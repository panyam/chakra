package host

import (
	"context"
	"fmt"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
)

// WithRunStore enables session persistence. Each completed turn appends its
// messages and its event stream to a run in store, so a surface can resume
// or fork the session later. With a durable store, that works across process
// restarts. Nil, the default, keeps the pre-persistence behavior, and history
// lives only in memory.
func WithRunStore(store agent.RunStore) AppOption {
	return func(o *appOptions) { o.store = store }
}

// ScopeRuns narrows the App's RunStore to the runs labelled with every pair
// in labels (store.Scoped). Runs the App creates or forks get the labels, and
// /sessions, /resume and /fork no longer see or reach any other run. A
// multi-user surface calls it with the signed-in user, so one user's
// commands can't load another's conversation.
//
// Call it before the App is shared and before it attaches a run. An App
// that already has a run returns an error, since that run may be outside
// the scope. With no RunStore it does nothing, and an empty labels map
// leaves the store as it is.
func (a *App) ScopeRuns(labels map[string]string) error {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.session.store == nil {
		return nil
	}
	if a.session.runID != "" {
		return fmt.Errorf("host: ScopeRuns after run %q is attached", a.session.runID)
	}
	a.session.store = store.Scoped(a.session.store, labels)
	return nil
}

// runBlobs returns where the session's images, files and offloaded tool
// results go. With a RunStore that keeps blobs (store.WithBlobs), they join
// the active run's, and a resumed session can still read them. Without one,
// they are in memory and go with the App.
//
// refs says whether events may refer to them. It is false for a RunStore
// without blobs, since its saved events would then refer to memory that a
// restart clears. Those events keep their bytes.
//
// The run is read on each call, since a session can resume another run or
// fork. It doesn't take turnMu, which the running turn holds.
func (a *App) runBlobs() (blobs func(context.Context) agent.RunBlobs, refs bool) {
	if k, ok := a.session.store.(agent.BlobKeeper); ok {
		if kept := k.Blobs(); kept != nil {
			return func(context.Context) agent.RunBlobs {
				return agent.RunBlobs{Store: kept, RunID: a.session.currentRunID()}
			}, true
		}
	}
	mem := agent.RunBlobs{Store: store.NewInMemoryBlobStore(), RunID: "app"}
	return func(context.Context) agent.RunBlobs { return mem }, a.session.store == nil
}

// packEvent moves the media in ev into the session's blobs, and leaves
// agent.BlobData in their place. So the event log holds a picture once however
// many events have it, and a client loads it only to show it. The messages
// that the model reads keep their bytes. If a blob can't be stored, the event
// keeps its bytes too, and saving the turn reports the fault.
func (a *App) packEvent(ev HostEvent) HostEvent {
	if !a.blobRefs {
		return ev
	}
	run := a.blobs(context.Background())
	if run.RunID == "" {
		return ev
	}
	pack := func(e agent.Event) agent.Event {
		if e.ToolResult == nil && e.Result == nil {
			return e
		}
		if out, err := run.PackEvents(context.Background(), []agent.Event{e}); err == nil {
			return out[0]
		}
		return e
	}
	switch ev.Kind {
	case HostRunnerEvent:
		ev.RunnerEvent = pack(ev.RunnerEvent)
	case HostSubAgentEvent:
		ev.SubAgent.Event = pack(ev.SubAgent.Event)
	case HostTurnDone:
		ev.Result = pack(agent.Event{Result: ev.Result}).Result
	}
	return ev
}

// Blob opens one of the session's images or files. The session's events refer
// to it with agent.BlobData, and agent.ParseBlobData reads the hash. The
// caller closes Body when Found. A hash that only another session has is
// Found=false.
func (a *App) Blob(ctx context.Context, hash string) (agent.GetBlobResponse, error) {
	run := a.blobs(ctx)
	if run.RunID == "" {
		return agent.GetBlobResponse{}, nil
	}
	return run.Store.GetBlob(ctx, agent.GetBlobRequest{RunID: run.RunID, Hash: hash})
}

// WithConnectionTypes builds the connections of the Types in t with t's
// builders, and every other connection as the host would. Unlike
// WithProviderBuilder, it keeps the host's own handling for the rest, such
// as the Responses provider's full-history warning. Ignored when Connections
// is nil, WithProvider is set, or WithProviderBuilder is set.
func WithConnectionTypes(t ConnectionTypes) AppOption {
	return func(o *appOptions) { o.connectionTypes = t }
}

// WithProviderBuilder overrides how Config.Connections entries are turned
// into providers. Tests inject a builder returning StubProviders;
// production uses DefaultProviderBuilder (OpenAI-compatible). Ignored when
// Connections is nil or WithProvider is set.
func WithProviderBuilder(b ProviderBuilder) AppOption {
	return func(o *appOptions) { o.providerBuilder = b }
}

// RunID returns the active persisted run, or "" when persistence is off
// or no run has been attached or created yet (the first turn creates
// one lazily). It takes no lock, so an Observer may call it from On while a
// turn runs.
func (a *App) RunID() string {
	return a.session.currentRunID()
}

// AttachRun binds the session to runID, resuming the run or creating it. An
// existing run's history is loaded and threaded (resume), and an absent one
// is created empty. Surfaces that name sessions call this at startup
// ("continue yesterday's run-x or start it fresh"). For a must-exist switch
// mid-session, use Resume.
func (a *App) AttachRun(ctx context.Context, runID string) error {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.session.store == nil {
		return fmt.Errorf("host: no RunStore configured")
	}
	resp, err := a.session.store.CreateRun(ctx, agent.CreateRunRequest{RunID: runID})
	if err != nil {
		return fmt.Errorf("host: attaching run %q: %w", runID, err)
	}
	if resp.Created {
		a.flushEventsLocked(ctx)
		a.events.switchRun(0, func() { a.session.setRunID(resp.RunID) })
		a.history = nil
		a.restoreFolders(ctx, "")
		a.restoreRunLocked(agent.Run{ID: resp.RunID})
		return nil
	}
	return a.resumeLocked(ctx, runID)
}

// Sessions lists the first page of persisted runs newest-first (the
// /sessions picker), or an error when no RunStore is configured. It is the
// first-page shim over SessionsPage; a surface that pages calls SessionsPage.
func (a *App) Sessions(ctx context.Context) ([]agent.RunInfo, error) {
	page, err := a.SessionsPage(ctx, "")
	if err != nil {
		return nil, err
	}
	return page.Runs, nil
}

// SessionPage is one page of the session picker. Runs holds the runs on this
// page, and HasMore reports whether another page exists. A caller asks for the
// first page with SessionsPage(""), and passes NextCursor back for each later
// one. The App also remembers the last cursor, and PageMore uses it for the
// /sessions "more" flow.
type SessionPage struct {
	Runs    []agent.RunInfo
	HasMore bool
	// NextCursor gets the next page from SessionsPage. It is empty on the
	// last page.
	NextCursor string
}

// SessionsPage returns one page of runs newest-first. The gorm and in-memory
// stores order by recency for free, and redis SCAN is unordered (see the
// runstore docs). An empty cursor starts from the most recent; any other value
// continues a prior page. The response's next cursor is remembered on the App
// so PageMore advances without the surface handling the opaque cursor. Errors
// when no RunStore is configured.
func (a *App) SessionsPage(ctx context.Context, cursor string) (SessionPage, error) {
	if a.session.store == nil {
		return SessionPage{}, fmt.Errorf("host: no RunStore configured")
	}
	resp, err := a.session.store.ListRuns(ctx, agent.ListRunsRequest{Cursor: cursor})
	if err != nil {
		return SessionPage{}, fmt.Errorf("host: listing sessions: %w", err)
	}
	a.session.rememberCursor(resp.NextCursor)
	return SessionPage{Runs: resp.Runs, HasMore: resp.NextCursor != "", NextCursor: resp.NextCursor}, nil
}

// PageMore returns the next page after the last SessionsPage call (the
// /sessions "more" flow), or an empty page when there is nothing more.
func (a *App) PageMore(ctx context.Context) (SessionPage, error) {
	cursor := a.session.nextCursor()
	if cursor == "" {
		return SessionPage{}, nil
	}
	return a.SessionsPage(ctx, cursor)
}

// maxSessionSearchScan bounds SearchSessions. Id-substring search has no
// store-side filter, so the host walks pages. The cap keeps a huge run set
// from turning a search into an unbounded scan. Content search is a future
// index.
const maxSessionSearchScan = 1000

// SearchSessions returns runs whose ID contains query (case-insensitive),
// newest-first, walking pages up to maxSessionSearchScan runs. The scan is
// bounded, so a match past the cap is not found. The limit is deliberate
// until a real search index exists.
func (a *App) SearchSessions(ctx context.Context, query string) ([]agent.RunInfo, error) {
	if a.session.store == nil {
		return nil, fmt.Errorf("host: no RunStore configured")
	}
	q := strings.ToLower(query)
	var out []agent.RunInfo
	cursor := ""
	scanned := 0
	for scanned < maxSessionSearchScan {
		resp, err := a.session.store.ListRuns(ctx, agent.ListRunsRequest{Cursor: cursor})
		if err != nil {
			return nil, fmt.Errorf("host: searching sessions: %w", err)
		}
		for _, r := range resp.Runs {
			scanned++
			if strings.Contains(strings.ToLower(r.ID), q) {
				out = append(out, r)
			}
		}
		if resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return out, nil
}

// Resume switches the session to an existing run. Its persisted messages
// replace the in-memory history, and subsequent turns append to it. An
// unknown runID is an error and changes nothing, so a typo cannot silently
// start an empty session. Use AttachRun for create-or-resume.
func (a *App) Resume(ctx context.Context, runID string) error {
	if err := a.resume(ctx, runID); err != nil {
		return err
	}
	a.announceUpdate(runChanged(runID), DispatchOptions{})
	return nil
}

func (a *App) resume(ctx context.Context, runID string) error {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.session.store == nil {
		return fmt.Errorf("host: no RunStore configured")
	}
	return a.resumeLocked(ctx, runID)
}

func (a *App) resumeLocked(ctx context.Context, runID string) error {
	resp, err := a.session.store.LoadRun(ctx, agent.LoadRunRequest{RunID: runID})
	if err != nil {
		return fmt.Errorf("host: loading run %q: %w", runID, err)
	}
	if !resp.Found {
		return fmt.Errorf("host: run %q not found", runID)
	}
	a.history = resp.Run.Messages
	a.flushEventsLocked(ctx)
	a.events.switchRun(len(resp.Run.Events), func() { a.session.setRunID(runID) })
	a.sent.restore(resp.Run.Labels[LabelClientMessages])
	a.restoreFolders(ctx, resp.Run.Labels[LabelFolders])
	a.restoreRunLocked(resp.Run)
	return nil
}

// restoreRunLocked hands run to every RunRestorer. Caller holds turnMu.
func (a *App) restoreRunLocked(run agent.Run) {
	if a.screen != nil {
		// The blocked messages belonged to the run being left.
		a.screen.Reset()
	}
	if a.taint != nil {
		// A new run has no history, and a resumed one brings its tool output
		// back, so the taint follows the messages.
		a.taint.Restore(run.Messages)
	}
	if a.policy != nil {
		// The user's approvals were for the run being left, and go.
		a.policy.Restore(run.Messages)
	}
	// After the gates, which it tells about the messages the run has read.
	a.restoreInbox(run)
	for _, ext := range a.extensions {
		if r, ok := ext.(RunRestorer); ok {
			r.RestoreRun(run)
		}
	}
}

// Fork copies the current run's log into a new run and switches the session
// to the copy. An empty newRunID asks the store to generate the ID. The copy
// diverges from the next turn on, and the original is left untouched.
//
// A positive atMessage forks from an earlier point (checkpoint/rewind). Only
// the first atMessage messages carry over, and the in-memory history rewinds
// to match by reloading the fork. A zero or negative atMessage forks the
// whole log. History is already the shared prefix then, so no reload is
// needed.
func (a *App) Fork(ctx context.Context, newRunID string, atMessage int) (string, error) {
	id, err := a.fork(ctx, newRunID, atMessage)
	if err == nil {
		a.announceUpdate(runChanged(id), DispatchOptions{})
	}
	return id, err
}

func (a *App) fork(ctx context.Context, newRunID string, atMessage int) (string, error) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	if a.session.store == nil {
		return "", fmt.Errorf("host: no RunStore configured")
	}
	if a.session.runID == "" {
		return "", fmt.Errorf("host: no active run to fork (run at least one turn first)")
	}
	// The fork copies the run's events, so the ones still waiting go in first.
	a.flushEventsLocked(ctx)
	resp, err := a.session.store.ForkRun(ctx, agent.ForkRunRequest{RunID: a.session.runID, NewRunID: newRunID, AtMessage: atMessage})
	if err != nil {
		return "", fmt.Errorf("host: forking run %q: %w", a.session.runID, err)
	}
	if !resp.Found {
		return "", fmt.Errorf("host: run %q not found", a.session.runID)
	}
	if !resp.Created {
		return "", fmt.Errorf("host: run %q already exists", newRunID)
	}
	if atMessage > 0 {
		return resp.RunID, a.resumeLocked(ctx, resp.RunID)
	}
	loaded, err := a.session.store.LoadRun(ctx, agent.LoadRunRequest{RunID: resp.RunID})
	if err != nil {
		return "", fmt.Errorf("host: loading fork %q: %w", resp.RunID, err)
	}
	a.events.switchRun(len(loaded.Run.Events), func() { a.session.setRunID(resp.RunID) })
	// Unread messages went to the original, and stay with it.
	a.inbox.restore(nil, 0)
	return resp.RunID, nil
}

// ensureRunLocked lazily creates the session's run before the first
// persisted turn. Caller holds turnMu.
func (a *App) ensureRunLocked(ctx context.Context) error {
	if a.session.runID != "" {
		return nil
	}
	resp, err := a.session.store.CreateRun(ctx, agent.CreateRunRequest{})
	if err != nil {
		return fmt.Errorf("host: creating run: %w", err)
	}
	a.session.setRunID(resp.RunID)
	a.persistFolders(ctx)
	a.emit(HostEvent{Kind: HostSessionChanged, RunID: resp.RunID})
	return nil
}

// persistTurnLocked appends the completed turn's messages (user message +
// appended messages). The turn's events reach the RunStore in the flush at
// the end of runOneTurn. A persistence failure renders as a warning, not a
// turn failure. The turn already succeeded and the in-memory session is still
// usable. Only durability degraded. A failed turn appends no messages,
// because RunTurn rolled the history back and the message log has to match
// it. Its events are still flushed, so a restart keeps the record of what it
// did (issue 71). Caller holds turnMu.
func (a *App) persistTurnLocked(ctx context.Context, msgs []agent.Message) {
	resp, err := a.session.store.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: a.session.runID, Messages: msgs})
	if err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: err.Error()})
	} else if !resp.Found {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: fmt.Sprintf("run %q disappeared from the store", a.session.runID)})
	}
}

// flushEventsLocked writes the events waiting in the spine to the RunStore
// and advances the persisted offset. Subscribe drains the Queue only from
// that offset forward, and a failed write leaves the offset alone, so the
// replay has no gap. A failure renders a warning. Caller holds turnMu.
func (a *App) flushEventsLocked(ctx context.Context) {
	if err := a.events.flush(ctx, a.session.store, a.session.currentRunID); err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: err.Error()})
	}
}
