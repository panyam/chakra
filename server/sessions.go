package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// DefaultSessionID is the id of the default session. An empty session_id
// routes to it. One agentweb server always has a default session. A client
// written before multi-session support sends no session_id, and it keeps
// working unchanged.
const DefaultSessionID = "default"

// ErrNoSessionFactory is returned by SessionManager.Create when the manager was
// built without a factory. Such a manager can only serve its pre-built default
// session, which is the single-App back-compat path.
var ErrNoSessionFactory = errors.New("web: session manager has no factory; cannot create sessions")

// ErrReservedLabel is CreateWith refusing a label the manager or the host
// keeps on a session's run itself: LabelOwner, LabelTitle, LabelSession,
// LabelSources and host.LabelClientMessages.
var ErrReservedLabel = errors.New("web: label is reserved")

// ErrSessionNotFound is returned by SetTitle and Delete for a session the
// manager neither holds nor finds in its store.
var ErrSessionNotFound = errors.New("web: session not found")

// ErrDefaultSession is Delete refusing the default session, which a server
// sets up itself and an empty session_id always addresses.
var ErrDefaultSession = errors.New("web: the default session can't be deleted")

// Labels the manager keeps on a session's run, so they survive a restart
// when there is a store. See agent.CreateRunRequest.Labels.
const (
	// LabelOwner holds the subject that created the session, on a server
	// with an identity function (WithIdentity).
	LabelOwner = "owner"
	// LabelTitle holds the session's title.
	LabelTitle = "title"
	// LabelSession scopes a private session's runs to the session itself
	// (WithPrivateSessions), so its /sessions sees no other session's runs.
	LabelSession = "session"
	// LabelSources holds what a product session works on, as a JSON list of
	// ids and names.
	LabelSources = "sources"
	// LabelPreset holds the preset the session was created with.
	LabelPreset = "preset"
)

// titleRunes caps the title made from the first user message.
const titleRunes = 60

// SessionInfo is what the roster shows for a session.
type SessionInfo struct {
	ID string
	// Owner is the subject that created the session, or "" on a server
	// without an identity function.
	Owner string
	// Title starts as the beginning of the first user message, and SetTitle
	// replaces it. "" before the first message.
	Title     string
	CreatedAt time.Time
	// UpdatedAt is when the session last had a turn, and CreatedAt before
	// its first one.
	UpdatedAt time.Time
	// Labels are the caller's labels from CreateWith, without the ones the
	// manager and the host keep (see ErrReservedLabel). With a store they
	// come from the run, so they survive a restart. Nil when there are none.
	Labels map[string]string
	// Sources are what a product session was created to work on, primary
	// first, with only ID and Name set. Nil for a product without sources.
	Sources []Source
	// Preset is the preset the session was created with (WithPresets), or ""
	// for the server's default.
	Preset string
	// Activity is what the session is doing as Sessions or Info returns. A
	// session that isn't loaded is host.ActivityIdle.
	Activity host.Activity
}

// SessionSpec says which session a factory is building an App for. A server
// whose Apps differ per session, such as one where each session runs its
// own scenario, picks the prompt, tools and servers from it.
type SessionSpec struct {
	// ID is the session id, which is also the run id when there is a store.
	ID string
	// Labels are the labels the session was created with (CreateRequest).
	// When Get rebuilds a session after a restart, they come from the stored
	// run, so the factory sees the same labels it saw at Create.
	Labels map[string]string
	// Sources are the ids of the product's sources the session works on,
	// primary first. The product has each of them, also when a session is
	// rebuilt after a restart. Empty for a product without Sources.
	Sources []string
	// Preset is how the session's agent should behave, as the client asked
	// (WithPresets). "" is the server's default. It is the same when a session
	// is rebuilt after a restart.
	Preset string
}

// CreateRequest is what SessionManager.CreateWith takes.
type CreateRequest struct {
	// Labels go on the session's run when it is created, before the factory
	// runs, and the factory gets them in SessionSpec. A reserved name fails
	// the call with ErrReservedLabel. Without a store they live in memory.
	Labels map[string]string
}

// reservedLabel reports whether the manager or the host writes the label.
func reservedLabel(name string) bool {
	switch name {
	case LabelOwner, LabelTitle, LabelSession, LabelSources, LabelPreset, host.LabelClientMessages, host.LabelFolders:
		return true
	}
	return false
}

// callerLabels returns labels without the reserved ones, or nil if none
// are left.
func callerLabels(labels map[string]string) map[string]string {
	var out map[string]string
	for k, v := range labels {
		if reservedLabel(k) {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

// SessionManager owns the live host.Apps of a single agentweb server. It holds
// one App per concurrent conversation, keyed by session id. It is safe for
// concurrent use. Get selects an App by a request's session_id, and an empty
// session_id resolves to the default session. New sessions are built on
// demand from a factory, and the factory produces a fresh App from the
// server's config.
//
// When a store is configured (NewSessionManagerWithStore), the manager is a
// live-App cache over a durable RunStore roster. Each session_id is a run id,
// and Create attaches a fresh run. Imagine a process restart drops a live App.
// The next Get for that session finds nothing cached, so it resumes the
// session's run from the store and rehydrates the App. The factory must build
// Apps with the same store attached (host.WithRunStore), so a rehydrated App
// keeps persisting. With no store the manager is a plain in-memory cache, and
// nothing survives a restart, as in the original behavior.
type SessionManager struct {
	mu       sync.Mutex
	sessions map[string]*host.App
	factory  func(context.Context, SessionSpec) (*host.App, error)
	// store, when non-nil, holds the durable roster, and the manager caches
	// live Apps over it. The factory attaches the SAME store to each App. So
	// Create attaches a run under the session id, and Get rehydrates a dropped
	// session by resuming that run. Nil keeps the pure in-memory behavior.
	store agent.RunStore
	// products builds and cleans up the sessions of each kind other than
	// chat, by product name. A product session's id starts with its name and
	// a dash, so the kind survives a restart without the store holding it.
	products map[string]Product
	// infos caches each session's owner, title and times. With a store the
	// run's labels and RunInfo are the durable copy, and a miss reloads them.
	infos map[string]*SessionInfo
	// scoped narrows each App's runs to its owner, or to itself when
	// private (see scopeFor). HostService sets it from its options.
	scoped bool
	// messaging tracks messages between sessions; see SendMessage.
	messaging messaging
}

// NewSessionManager returns a manager whose Create builds fresh Apps from
// factory. factory may be nil, in which case the manager can only serve a
// default session registered via SetDefault and Create returns
// ErrNoSessionFactory. The manager has no durable store. Sessions exist only in
// memory and do not survive a process restart. Use NewSessionManagerWithStore
// for persistence.
func NewSessionManager(factory func(context.Context) (*host.App, error)) *SessionManager {
	return NewSessionManagerFor(ignoreSpec(factory), nil)
}

// NewSessionManagerWithStore returns a manager that caches live Apps over the
// durable RunStore store. Each session_id is a run id, and Create attaches a
// run under a freshly minted id. After a restart a session is not cached, so
// Get resumes its run and rehydrates it, and the session survives the
// restart. The factory must attach the SAME RunStore to every App it builds
// (via host.WithRunStore), or a rehydrated App will not persist. A nil store
// is equivalent to NewSessionManager.
func NewSessionManagerWithStore(factory func(context.Context) (*host.App, error), store agent.RunStore) *SessionManager {
	return NewSessionManagerFor(ignoreSpec(factory), store)
}

// NewSessionManagerFor is NewSessionManagerWithStore with a factory that
// gets the session it builds for. Create and CreateWith call it with the
// new session's id and labels. After a restart, Get calls it with the id
// and the labels stored on the run, so a session comes back with the App it
// started with. A nil store keeps sessions in memory only, as
// NewSessionManager does, and a nil factory serves only the default
// session.
func NewSessionManagerFor(factory func(context.Context, SessionSpec) (*host.App, error), store agent.RunStore) *SessionManager {
	return &SessionManager{sessions: map[string]*host.App{}, factory: factory, store: store, infos: map[string]*SessionInfo{}}
}

// ignoreSpec adapts a factory that doesn't need the session. Nil stays nil.
func ignoreSpec(f func(context.Context) (*host.App, error)) func(context.Context, SessionSpec) (*host.App, error) {
	if f == nil {
		return nil
	}
	return func(ctx context.Context, _ SessionSpec) (*host.App, error) { return f(ctx) }
}

// resolve maps an empty id to the default session id, so an empty session_id on
// the wire always addresses the default session.
func resolve(id string) string {
	if id == "" {
		return DefaultSessionID
	}
	return id
}

// SetDefault registers app as the default session, and an empty session_id
// routes to it. It is called once at startup, and it does not close a prior
// default.
func (m *SessionManager) SetDefault(app *host.App) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[DefaultSessionID] = app
	m.infos[DefaultSessionID] = &SessionInfo{ID: DefaultSessionID, CreatedAt: now, UpdatedAt: now}
}

// Create builds a fresh App via the factory, stores it under a newly minted id,
// and returns the id with the App. It returns ErrNoSessionFactory when the
// manager has no factory. A factory error is propagated and nothing is stored.
//
// With a store configured, the minted id is also the run id. Create attaches a
// fresh run to the App (host.App.AttachRun), so the session is on the durable
// roster and survives a restart. An AttachRun error is propagated and nothing is
// stored. Without a store the id is just an in-memory key and no run is created.
func (m *SessionManager) Create(ctx context.Context) (string, *host.App, error) {
	return m.create(ctx, SessionInfo{})
}

// CreateWith is Create with labels. The labels are on the session's run
// from the moment it exists, so the caller needs no SetRunLabels call
// afterwards, and the factory gets them with the id. A label the manager or
// the host keeps itself returns ErrReservedLabel, and nothing is built.
func (m *SessionManager) CreateWith(ctx context.Context, req CreateRequest) (string, *host.App, error) {
	for k := range req.Labels {
		if reservedLabel(k) {
			return "", nil, fmt.Errorf("%w: %s", ErrReservedLabel, k)
		}
	}
	return m.create(ctx, SessionInfo{Labels: maps.Clone(req.Labels)})
}

// create is Create for a session with with's owner, labels and preset.
func (m *SessionManager) create(ctx context.Context, with SessionInfo) (string, *host.App, error) {
	if m.factory == nil {
		return "", nil, ErrNoSessionFactory
	}
	id := m.mintID()
	app, err := m.factory(ctx, SessionSpec{ID: id, Labels: maps.Clone(with.Labels), Preset: with.Preset})
	if err != nil {
		return "", nil, err
	}
	if err := m.adoptAs(ctx, id, app, with); err != nil {
		return "", nil, err
	}
	return id, app, nil
}

// Adopt adds an App built elsewhere under a newly minted id. A session builder
// builds that App from a request's provider spec. When the manager has a
// store, Adopt attaches a run, exactly as Create does for a factory-built App.
// On an AttachRun error the App is closed and nothing is stored.
func (m *SessionManager) Adopt(ctx context.Context, app *host.App) (string, error) {
	return m.adopt(ctx, app, "")
}

func (m *SessionManager) adopt(ctx context.Context, app *host.App, owner string) (string, error) {
	id := m.mintID()
	if err := m.adoptAs(ctx, id, app, SessionInfo{Owner: owner}); err != nil {
		return "", err
	}
	return id, nil
}

// adoptAs stores app under id, attaching a run first when there is a store.
// with has the owner, the sources, the preset and the caller's labels, already checked
// against the reserved names. With a store they all go on the run.
func (m *SessionManager) adoptAs(ctx context.Context, id string, app *host.App, with SessionInfo) error {
	owner := with.Owner
	if m.store != nil {
		// session_id == run id. The manager creates the run itself, so its
		// labels are written with it, and AttachRun then resumes it. A later
		// Get can rehydrate it from the durable roster.
		labels := agent.MergeLabels(maps.Clone(with.Labels), m.scopeFor(id, owner))
		if len(with.Sources) > 0 {
			labels = agent.MergeLabels(labels, map[string]string{LabelSources: encodeSources(with.Sources)})
		}
		if with.Preset != "" {
			labels = agent.MergeLabels(labels, map[string]string{LabelPreset: with.Preset})
		}
		if owner != "" {
			labels = agent.MergeLabels(labels, map[string]string{LabelOwner: owner})
		}
		err := app.ScopeRuns(m.scopeFor(id, owner))
		if err == nil {
			_, err = m.store.CreateRun(ctx, agent.CreateRunRequest{RunID: id, Labels: labels})
		}
		if err == nil {
			err = app.AttachRun(ctx, id)
		}
		if err != nil {
			app.Close()
			return err
		}
	}
	now := time.Now()
	m.mu.Lock()
	m.sessions[id] = app
	with.ID, with.CreatedAt, with.UpdatedAt = id, now, now
	m.infos[id] = &with
	m.mu.Unlock()
	return nil
}

// scopeFor returns the labels a session's App is scoped to (host.App.ScopeRuns),
// or nil when the manager doesn't scope. A signed-in user's sessions share
// one scope, so /sessions shows all of that user's runs. A private session
// without an owner is scoped to itself.
func (m *SessionManager) scopeFor(id, owner string) map[string]string {
	switch {
	case !m.scoped:
		return nil
	case owner != "":
		return map[string]string{LabelOwner: owner}
	default:
		return map[string]string{LabelSession: id}
	}
}

// Get returns the App for id and whether it was found. An empty id resolves to
// the default session. A missing session is app state (found=false), not an
// error, so the caller maps it to a Connect CodeNotFound.
//
// With a store configured, Get rehydrates a session that is not cached, for
// example one a process restart dropped. Get builds a fresh App via the
// factory and resumes the run with this session id. If the store does not know
// the run, Get returns found=false, which is still app state and not an
// error. Rehydration makes store round-trips (LoadRun), and ctx covers them.
// The App build and resume run outside the manager lock, so a slow factory
// does not serialize concurrent session access. A lost race closes the
// redundant App.
//
// A session that exists but can't be rebuilt, because its factory or product
// returned an error, is also found=false. HostService tells its caller that
// error.
func (m *SessionManager) Get(ctx context.Context, id string) (*host.App, bool) {
	app, err := m.load(ctx, id)
	return app, err == nil
}

// load is Get with the reason. ErrSessionNotFound means there is no such
// session, and any other error says why it can't be rebuilt.
func (m *SessionManager) load(ctx context.Context, id string) (*host.App, error) {
	rid := resolve(id)
	m.mu.Lock()
	app, ok := m.sessions[rid]
	m.mu.Unlock()
	if ok {
		return app, nil
	}
	if m.store == nil {
		return nil, ErrSessionNotFound
	}
	// The id says which kind of session to rebuild. A product builds on the
	// folders it used before the restart, which it finds by the id.
	var build func(context.Context) (*host.App, error)
	if name := productOf(rid); name != "" {
		m.mu.Lock()
		p, ok := m.products[name]
		m.mu.Unlock()
		if !ok {
			return nil, ErrSessionNotFound
		}
		build = func(ctx context.Context) (*host.App, error) {
			// Build makes a folder for the id, so check that the session
			// exists first.
			info, ok := m.Info(ctx, rid)
			if !ok {
				return nil, ErrSessionNotFound
			}
			chosen, err := p.reopen(ctx, info.Sources)
			if err != nil {
				return nil, err
			}
			return p.Build(ctx, SessionSpec{ID: rid, Sources: sourceIDs(chosen), Preset: info.Preset})
		}
	} else if m.factory != nil {
		// The factory gets the labels the session was created with, so it
		// rebuilds the App it built at Create.
		build = func(ctx context.Context) (*host.App, error) {
			info, ok := m.Info(ctx, rid)
			if !ok {
				return nil, ErrSessionNotFound
			}
			return m.factory(ctx, SessionSpec{ID: rid, Labels: info.Labels, Preset: info.Preset})
		}
	}
	if build == nil {
		return nil, ErrSessionNotFound
	}
	app, err := build(ctx)
	if err != nil {
		return nil, err
	}
	if m.scoped {
		info, ok := m.Info(ctx, rid)
		if !ok {
			app.Close()
			return nil, ErrSessionNotFound
		}
		if err := app.ScopeRuns(m.scopeFor(rid, info.Owner)); err != nil {
			app.Close()
			return nil, err
		}
	}
	if err := app.Resume(ctx, rid); err != nil {
		// An unknown run or a load failure counts as not found. The caller maps
		// it to a Connect CodeNotFound, exactly as for a never-created session.
		app.Close()
		return nil, ErrSessionNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// A concurrent Get may have rehydrated the same session; keep the first
	// winner and drop ours so only one live App backs a session.
	if existing, ok := m.sessions[rid]; ok {
		app.Close()
		return existing, nil
	}
	m.sessions[rid] = app
	return app, nil
}

// List returns the ids of every session, newest UpdatedAt first. It is
// Sessions without the details. ctx covers the store round-trips.
func (m *SessionManager) List(ctx context.Context) []string {
	infos := m.Sessions(ctx)
	ids := make([]string, len(infos))
	for i, info := range infos {
		ids[i] = info.ID
	}
	return ids
}

// Close closes the App for id and drops it from the live cache, returning
// whether a live session was found. An empty id resolves to the default session.
// Closing is idempotent, and a second Close of the same id returns false. With
// a store configured, Close does NOT delete the run from the store. It evicts
// only the live App, so a later Get rehydrates the session from its persisted
// run.
func (m *SessionManager) Close(id string) bool {
	rid := resolve(id)
	m.mu.Lock()
	app, ok := m.sessions[rid]
	if ok {
		delete(m.sessions, rid)
		delete(m.infos, rid)
	}
	m.mu.Unlock()
	if ok {
		app.Close()
		m.cleanup(rid)
	}
	return ok
}

// Delete removes session id for good (#544). It closes the live App, if
// any, and deletes the session's run from the store, so neither Get nor
// Sessions finds it again, including after a restart. A product session's
// files are removed too. Without a store, the session lives only in memory,
// and Delete is Close.
//
// It returns ErrDefaultSession for the default session, ErrSessionNotFound
// for an unknown one, and agent.ErrRunDeleteUnsupported, with the session
// left open, when the store is no agent.RunDeleter.
func (m *SessionManager) Delete(ctx context.Context, id string) error {
	rid := resolve(id)
	if rid == DefaultSessionID {
		return ErrDefaultSession
	}
	if m.store == nil {
		if !m.Close(rid) {
			return ErrSessionNotFound
		}
		return nil
	}
	d, ok := m.store.(agent.RunDeleter)
	if !ok {
		return agent.ErrRunDeleteUnsupported
	}
	if _, ok := m.Info(ctx, rid); !ok {
		return ErrSessionNotFound
	}
	m.Close(rid)
	resp, err := d.DeleteRun(ctx, agent.DeleteRunRequest{RunID: rid})
	// A Get racing the delete may have resumed the run in between. Close
	// that App too, so no live session outlives its run.
	m.Close(rid)
	if err != nil {
		return err
	}
	if !resp.Found {
		return ErrSessionNotFound
	}
	m.mu.Lock()
	p, ok := m.products[productOf(rid)]
	m.mu.Unlock()
	if ok && p.Close != nil {
		p.Close(rid)
	}
	return nil
}

// cleanup removes what a product session left on disk once the session can't
// come back, which is when there is no store to resume it from.
func (m *SessionManager) cleanup(id string) {
	if m.store != nil {
		return
	}
	m.mu.Lock()
	p, ok := m.products[productOf(id)]
	m.mu.Unlock()
	if ok && p.Close != nil {
		p.Close(id)
	}
}

// productOf returns the product a session id belongs to, or "" for chat.
func productOf(id string) string {
	name, _, ok := strings.Cut(id, "-")
	if !ok {
		return ""
	}
	return name
}

// addProduct registers a kind of session the manager can create and
// rehydrate. A product name can't hold a dash, since the name ends at the
// first dash of a session id.
func (m *SessionManager) addProduct(p Product) error {
	if p.Name == "" || p.Name == "chat" || strings.Contains(p.Name, "-") {
		return fmt.Errorf("web: product name %q must be non-empty, not chat, and hold no dash", p.Name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.products == nil {
		m.products = map[string]Product{}
	}
	m.products[p.Name] = p
	return nil
}

// CreateProduct builds a session of the named product under a fresh id that
// starts with the name. With a store it attaches a run, as Create does, so the
// session survives a restart. On a build or AttachRun error nothing is stored
// and the product's Close removes what the build left.
//
// sources are ids from the product's Sources, primary first. None picks the
// only source of a product with one. An id the product doesn't have, or none
// for a product with several, is ErrBadSource.
func (m *SessionManager) CreateProduct(ctx context.Context, name string, sources ...string) (string, error) {
	return m.createProduct(ctx, name, SessionInfo{}, sources)
}

func (m *SessionManager) createProduct(ctx context.Context, name string, with SessionInfo, sources []string) (string, error) {
	m.mu.Lock()
	p, ok := m.products[name]
	m.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("web: no product %q", name)
	}
	chosen, err := p.choose(ctx, sources)
	if err != nil {
		return "", err
	}
	id := name + "-" + m.mintID()
	with.Sources = chosen
	app, err := p.Build(ctx, SessionSpec{ID: id, Sources: sourceIDs(chosen), Preset: with.Preset})
	if err == nil {
		err = m.adoptAs(ctx, id, app, with)
	}
	if err != nil {
		if p.Close != nil {
			p.Close(id)
		}
		return "", err
	}
	return id, nil
}

// CloseAll closes every live session and empties the roster. It is used to tear
// the whole server down.
func (m *SessionManager) CloseAll() {
	m.messaging.close()
	m.mu.Lock()
	apps := make(map[string]*host.App, len(m.sessions))
	for id, app := range m.sessions {
		apps[id] = app
		delete(m.sessions, id)
		delete(m.infos, id)
	}
	m.mu.Unlock()
	for id, app := range apps {
		app.Close()
		m.cleanup(id)
	}
}

// mintID returns a fresh, unpredictable session id (crypto/rand hex). It never
// collides with DefaultSessionID. The id has 128 bits, so in practice it never
// collides with a live session.
func (m *SessionManager) mintID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Info returns the session's owner, title and times, and whether the session
// exists. An empty id resolves to the default session. With a store, a
// session the manager hasn't seen since a restart is read from its run.
func (m *SessionManager) Info(ctx context.Context, id string) (SessionInfo, bool) {
	info, ok := m.info(ctx, resolve(id))
	if ok {
		m.mu.Lock()
		info.Activity = activityOf(m.sessions[info.ID])
		m.mu.Unlock()
	}
	return info, ok
}

// activityOf is app's activity, and idle for a session that isn't loaded.
func activityOf(app *host.App) host.Activity {
	if app == nil {
		return host.ActivityIdle
	}
	return app.Activity()
}

func (m *SessionManager) info(ctx context.Context, rid string) (SessionInfo, bool) {
	m.mu.Lock()
	if i, ok := m.infos[rid]; ok {
		c := *i
		c.Labels = maps.Clone(c.Labels)
		m.mu.Unlock()
		return c, true
	}
	m.mu.Unlock()
	if m.store == nil {
		return SessionInfo{}, false
	}
	resp, err := agent.LoadRunInfo(ctx, m.store, agent.LoadRunInfoRequest{RunID: rid})
	if err != nil || !resp.Found {
		return SessionInfo{}, false
	}
	info := infoFromRunInfo(resp.Info)
	m.mu.Lock()
	defer m.mu.Unlock()
	if i, ok := m.infos[rid]; ok {
		c := *i
		c.Labels = maps.Clone(c.Labels)
		return c, true
	}
	m.infos[rid] = &info
	c := info
	c.Labels = maps.Clone(c.Labels)
	return c, true
}

func infoFromRunInfo(r agent.RunInfo) SessionInfo {
	return SessionInfo{ID: r.ID, Owner: r.Labels[LabelOwner], Title: r.Labels[LabelTitle], CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Labels: callerLabels(r.Labels), Sources: decodeSources(r.Labels[LabelSources]), Preset: r.Labels[LabelPreset]}
}

// SetTitle replaces the session's title, for example with one a model wrote
// after the first turn. With a store the title is kept on the run, so it
// survives a restart. An empty title clears it, and the next turn sets the
// default again. An unknown session is ErrSessionNotFound.
func (m *SessionManager) SetTitle(ctx context.Context, id, title string) error {
	rid := resolve(id)
	if _, ok := m.Info(ctx, rid); !ok {
		return ErrSessionNotFound
	}
	if m.store != nil && rid != DefaultSessionID {
		resp, err := m.store.SetRunLabels(ctx, agent.SetRunLabelsRequest{RunID: rid, Labels: map[string]string{LabelTitle: title}})
		if err != nil {
			return err
		}
		if !resp.Found {
			return ErrSessionNotFound
		}
	}
	m.mu.Lock()
	if i, ok := m.infos[rid]; ok {
		i.Title = title
	}
	m.mu.Unlock()
	return nil
}

// SubmitRequest is one user message for SessionManager.Submit. The
// webv1.SubmitRequest proto is the wire form that HostService.Submit takes,
// and this is the Go form that a server driving the manager itself builds.
type SubmitRequest struct {
	// SessionID names the session. Empty means the default session.
	SessionID string
	// Input is the user's message, as they typed it.
	Input string
	// Options are the turn's options, such as ClientMessageID and
	// ResponseSchema, passed to App.Submit as they are.
	Options host.TurnOptions
}

// SubmitResponse is what SessionManager.Submit returns.
type SubmitResponse struct {
	// Steered is App.Submit's steered: true when a turn was already running
	// and the message joined it.
	Steered bool
}

// Submit hands a user message to a session, as App.Submit does, and records
// the turn in the roster. A session with no title gets one from the first
// line of req.Input, and the session's UpdatedAt moves to now. It returns
// when App.Submit does: at the end of the turn, or at once for a steer. A
// session the manager doesn't know returns ErrSessionNotFound. A server that
// drives sessions through Get and App.Submit gets no title, so it calls this
// instead.
func (m *SessionManager) Submit(ctx context.Context, req SubmitRequest) (SubmitResponse, error) {
	app, ok := m.Get(ctx, req.SessionID)
	if !ok {
		return SubmitResponse{}, ErrSessionNotFound
	}
	m.noteTurn(ctx, req.SessionID, req.Input)
	steered, err := app.Submit(ctx, req.Input, req.Options)
	return SubmitResponse{Steered: steered}, err
}

// Accept hands a user message to a session as host.App.Accept does, and
// records it in the roster as Submit does. It returns once the session has
// accepted the message, and the turn's events reach the session's
// observers. A resend (Resent) leaves the roster alone. A session the
// manager doesn't know returns ErrSessionNotFound, and a reused
// ClientMessageID with other input returns host.ErrClientMessageIDReused.
func (m *SessionManager) Accept(ctx context.Context, req SubmitRequest) (host.AcceptResult, error) {
	app, ok := m.Get(ctx, req.SessionID)
	if !ok {
		return host.AcceptResult{}, ErrSessionNotFound
	}
	res, err := app.Accept(ctx, req.Input, req.Options)
	if err == nil && !res.Resent {
		m.noteTurn(ctx, req.SessionID, req.Input)
	}
	return res, err
}

// noteTurn records a turn starting on the session: it sets the default
// title from input when the session has none, and moves UpdatedAt.
func (m *SessionManager) noteTurn(ctx context.Context, id, input string) {
	rid := resolve(id)
	info, ok := m.Info(ctx, rid)
	if !ok {
		return
	}
	if info.Title == "" {
		if t := titleFrom(input); t != "" {
			_ = m.SetTitle(ctx, rid, t)
		}
	}
	m.mu.Lock()
	if i, ok := m.infos[rid]; ok {
		i.UpdatedAt = time.Now()
	}
	m.mu.Unlock()
}

// titleFrom returns the first line of input, cut to titleRunes runes with an
// ellipsis when it is longer.
func titleFrom(input string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(input), "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= titleRunes {
		return line
	}
	r := []rune(line)
	return strings.TrimSpace(string(r[:titleRunes])) + "…"
}

// Sessions returns every session in the roster, newest UpdatedAt first. With
// a store it reads the durable roster, so sessions from before a restart are
// listed with their owner, title and times, and it adds any live session the
// store doesn't hold yet. Without a store it returns the live sessions.
func (m *SessionManager) Sessions(ctx context.Context) []SessionInfo {
	var out []SessionInfo
	seen := map[string]bool{}
	if m.store != nil {
		cursor := ""
		for {
			resp, err := m.store.ListRuns(ctx, agent.ListRunsRequest{Cursor: cursor})
			if err != nil {
				break
			}
			for _, r := range resp.Runs {
				if !seen[r.ID] {
					seen[r.ID] = true
					out = append(out, infoFromRunInfo(r))
				}
			}
			if resp.NextCursor == "" {
				break
			}
			cursor = resp.NextCursor
		}
	}
	m.mu.Lock()
	for id := range m.sessions {
		if seen[id] {
			continue
		}
		seen[id] = true
		if i, ok := m.infos[id]; ok {
			out = append(out, *i)
		} else {
			out = append(out, SessionInfo{ID: id})
		}
	}
	for i := range out {
		out[i].Activity = activityOf(m.sessions[out[i].ID])
	}
	m.mu.Unlock()
	slices.SortStableFunc(out, compareSessions)
	return out
}
