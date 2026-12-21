package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	// ErrWaiting means the workflow reached an Await whose signal has not
	// arrived. Await returns it, and the workflow returns it unchanged. The
	// engine then ends the run as StateWaiting. Nothing stays in memory.
	ErrWaiting = errors.New("durable: waiting for a signal")
	// ErrExists means Start was called with an ID that already has a journal.
	ErrExists = errors.New("durable: workflow already exists")
	// ErrNotFound means Resume or Signal named an ID with no journal.
	ErrNotFound = errors.New("durable: no such workflow")
	// ErrUnknownWorkflow means the journal names a workflow this engine has
	// not registered. The resuming program must register the same names.
	ErrUnknownWorkflow = errors.New("durable: workflow not registered")
	// ErrVersion means the journal was started on a different version of the
	// workflow than the one registered now.
	ErrVersion = errors.New("durable: workflow version changed")
	// ErrNondeterministic means a replay did not reach a step the journal
	// recorded, so the code no longer makes the same calls.
	ErrNondeterministic = errors.New("durable: replay did not reach a recorded step")
	// ErrDuplicateStep means one run called two steps with the same name.
	// Steps are found by name on replay, so names must be unique. Put the
	// loop index or the task ID in the name.
	ErrDuplicateStep = errors.New("durable: step name used twice")
	// ErrConflict means another engine wrote a step to this journal while
	// this one ran it. The other engine now owns the run.
	ErrConflict = errors.New("durable: another engine is running this workflow")
)

// Workflow is the code of a workflow. It calls Step, Go and Await on x, and
// its return value becomes Status.Output. It runs again from the top on every
// resume, so code between steps must make the same calls in the same
// situation. Clock reads, random numbers and I/O belong inside steps.
type Workflow func(ctx context.Context, x *Exec) (any, error)

// State is where a workflow run ended.
type State string

const (
	StateDone    State = "done"
	StateWaiting State = "waiting"
	StateFailed  State = "failed"
)

// Status is the outcome of Start or Resume.
type Status struct {
	ID    string
	State State
	// Waiting names the signals the run stopped on, sorted, when State is
	// StateWaiting.
	Waiting []string
	// Output is the workflow's return value as JSON, when State is StateDone.
	Output json.RawMessage
	// Error is the workflow's error text, when State is StateFailed.
	Error string
}

type registered struct {
	version string
	fn      Workflow
}

// Engine runs workflows over a JournalStore. Register every workflow before
// calling Start or Resume. An Engine is safe for concurrent use, and several
// engines may share one store: Append's length check lets only one of them
// write each position.
type Engine struct {
	store JournalStore
	now   func() time.Time

	mu        sync.RWMutex
	workflows map[string]registered
	kinds     map[string]KindFunc
}

// Option configures an Engine.
type Option func(*Engine)

// WithClock sets the clock that stamps journal entries. Tests use it.
func WithClock(now func() time.Time) Option { return func(e *Engine) { e.now = now } }

// New returns an Engine that keeps its journals in store.
func New(store JournalStore, opts ...Option) *Engine {
	e := &Engine{store: store, now: time.Now, workflows: map[string]registered{}}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Register adds a workflow under name. Start records version in the journal,
// and Resume refuses a journal started on another version: a deploy between a
// suspend and its resume could otherwise replay old steps through new code.
// Registering a name again replaces it.
func (e *Engine) Register(name, version string, wf Workflow) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.workflows[name] = registered{version: version, fn: wf}
}

func (e *Engine) lookup(name string) (registered, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	r, ok := e.workflows[name]
	return r, ok
}

// Start opens a journal for id and runs the workflow name with input until it
// finishes or waits. An id that already has a journal is ErrExists; use Resume
// for it.
func (e *Engine) Start(ctx context.Context, id, name string, input any) (Status, error) {
	reg, ok := e.lookup(name)
	if !ok {
		return Status{}, fmt.Errorf("%w: %q", ErrUnknownWorkflow, name)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return Status{}, fmt.Errorf("durable: input: %w", err)
	}
	start := Entry{Seq: 0, Kind: EntryStart, Name: name, Version: reg.version, Value: raw, Time: e.now()}
	resp, err := e.store.Append(ctx, AppendRequest{ID: id, After: 0, Entries: []Entry{start}})
	if err != nil {
		return Status{}, err
	}
	if resp.Conflict {
		return Status{}, fmt.Errorf("%w: %q", ErrExists, id)
	}
	return e.run(ctx, id, reg, []Entry{start})
}

// Resume loads id's journal and runs its workflow again. Recorded steps
// return their results without running, and the run goes on from the first
// step with no result. A finished workflow returns its recorded Status.
func (e *Engine) Resume(ctx context.Context, id string) (Status, error) {
	resp, err := e.store.Load(ctx, LoadRequest{ID: id})
	if err != nil {
		return Status{}, err
	}
	if !resp.Found || len(resp.Entries) == 0 {
		return Status{}, fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	start := resp.Entries[0]
	reg, ok := e.lookup(start.Name)
	if !ok {
		return Status{}, fmt.Errorf("%w: %q", ErrUnknownWorkflow, start.Name)
	}
	if reg.version != start.Version {
		return Status{}, fmt.Errorf("%w: %q started on %q, registered %q", ErrVersion, id, start.Version, reg.version)
	}
	if last := resp.Entries[len(resp.Entries)-1]; last.Kind == EntryEnd {
		return endStatus(id, last), nil
	}
	return e.run(ctx, id, reg, resp.Entries)
}

// Signal records a signal for id. An Await on name returns payload, on this
// run or the next. Signal does not resume the workflow; call Resume after it.
// A signal that arrives while another engine runs the workflow is kept, and
// that engine's next step still succeeds.
func (e *Engine) Signal(ctx context.Context, id, name string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("durable: signal payload: %w", err)
	}
	for {
		resp, err := e.store.Load(ctx, LoadRequest{ID: id})
		if err != nil {
			return err
		}
		if !resp.Found {
			return fmt.Errorf("%w: %q", ErrNotFound, id)
		}
		n := len(resp.Entries)
		sig := Entry{Seq: n, Kind: EntrySignal, Name: name, Value: raw, Time: e.now()}
		ar, err := e.store.Append(ctx, AppendRequest{ID: id, After: n, Entries: []Entry{sig}})
		if err != nil {
			return err
		}
		if !ar.Conflict {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

func (e *Engine) run(ctx context.Context, id string, reg registered, entries []Entry) (Status, error) {
	x := newExec(e, id, entries)
	out, werr := reg.fn(ctx, x)
	// A workflow may return before a step it started with Go finishes. Wait
	// for it, so its result is recorded before the end entry.
	x.wg.Wait()
	if errors.Is(werr, ErrConflict) || errors.Is(werr, ErrUnknownKind) {
		// Another engine owns the run, or this program lacks a kind the
		// journal needs. Neither is the workflow's outcome, so nothing is
		// recorded, and a fixed deploy can resume.
		return Status{}, werr
	}
	if werr == nil || errors.Is(werr, ErrWaiting) {
		// A failed run may stop before steps an earlier run recorded, so
		// only a finished or waiting run is checked.
		if missed := x.unreached(); len(missed) > 0 {
			return Status{}, fmt.Errorf("%w: %v", ErrNondeterministic, missed)
		}
	}
	if errors.Is(werr, ErrWaiting) {
		return Status{ID: id, State: StateWaiting, Waiting: x.waitingOn()}, nil
	}
	if ctx.Err() != nil {
		// The engine is stopping, not the workflow failing. Record nothing,
		// so a resume runs the rest.
		return Status{}, ctx.Err()
	}
	end := Entry{Kind: EntryEnd}
	if werr != nil {
		end.Error = werr.Error()
	} else if end.Value, werr = json.Marshal(out); werr != nil {
		end.Value, end.Error = nil, "durable: output: "+werr.Error()
	}
	if err := x.append(ctx, end); err != nil {
		return Status{}, err
	}
	return endStatus(id, end), nil
}

func endStatus(id string, end Entry) Status {
	if end.Error != "" {
		return Status{ID: id, State: StateFailed, Error: end.Error}
	}
	return Status{ID: id, State: StateDone, Output: end.Value}
}

// Exec is one run of a workflow. The workflow gets it as an argument and
// passes it to Step, Go and Await.
type Exec struct {
	engine *Engine
	id     string
	input  json.RawMessage

	mu       sync.Mutex
	n        int              // journal length this run has seen
	steps    map[string]Entry // recorded steps by name
	signals  map[string]Entry // first recorded signal by name
	called   map[string]bool  // step names this run has called
	awaiting map[string]bool  // signals this run is waiting on
	wg       sync.WaitGroup   // steps started with Go and still running
}

func newExec(e *Engine, id string, entries []Entry) *Exec {
	x := &Exec{
		engine: e, id: id, input: entries[0].Value, n: len(entries),
		steps: map[string]Entry{}, signals: map[string]Entry{},
		called: map[string]bool{}, awaiting: map[string]bool{},
	}
	for _, en := range entries[1:] {
		x.note(en)
	}
	return x
}

func (x *Exec) note(en Entry) {
	switch en.Kind {
	case EntryStep:
		x.steps[en.Name] = en
	case EntrySignal:
		if _, seen := x.signals[en.Name]; !seen {
			x.signals[en.Name] = en
		}
	}
}

// ID returns the workflow's ID.
func (x *Exec) ID() string { return x.id }

// Input decodes the workflow's input into v.
func (x *Exec) Input(v any) error { return json.Unmarshal(x.input, v) }

// claim marks a step name as called. It returns the recorded entry when the
// journal has one.
func (x *Exec) claim(name string) (Entry, bool, error) {
	if name == "" {
		return Entry{}, false, errors.New("durable: a step needs a name")
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.called[name] {
		return Entry{}, false, fmt.Errorf("%w: %q", ErrDuplicateStep, name)
	}
	x.called[name] = true
	en, ok := x.steps[name]
	return en, ok, nil
}

// append writes one entry at the end of the journal. If the journal grew
// since this run last saw it, and every new entry is a signal, the run takes
// the signals in and tries again. A new step means another engine is running
// the workflow, and the append fails with ErrConflict.
func (x *Exec) append(ctx context.Context, en Entry) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	en.Time = x.engine.now()
	for {
		en.Seq = x.n
		resp, err := x.engine.store.Append(ctx, AppendRequest{ID: x.id, After: x.n, Entries: []Entry{en}})
		if err != nil {
			return err
		}
		if !resp.Conflict {
			x.n++
			x.note(en)
			return nil
		}
		lr, err := x.engine.store.Load(ctx, LoadRequest{ID: x.id})
		if err != nil {
			return err
		}
		for _, got := range lr.Entries[x.n:] {
			if got.Kind != EntrySignal {
				return fmt.Errorf("%w: %q", ErrConflict, x.id)
			}
			x.note(got)
		}
		x.n = len(lr.Entries)
	}
}

func (x *Exec) unreached() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var missed []string
	for name := range x.steps {
		if !x.called[name] {
			missed = append(missed, name)
		}
	}
	sort.Strings(missed)
	return missed
}

func (x *Exec) waitingOn() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var names []string
	for name := range x.awaiting {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

type keyCtx struct{}

// Key returns the idempotency key of the step running in ctx, as
// "<workflow id>/<step name>", or "" outside a step. A step runs at least
// once: if the process dies after the step's side effect and before its
// result is recorded, a resume runs it again. A tool that drops a second call
// with the same key makes that safe.
func Key(ctx context.Context) string {
	k, _ := ctx.Value(keyCtx{}).(string)
	return k
}

// StepError is a step's recorded failure. A replay returns it instead of
// running the step again.
type StepError struct {
	Step string
	Msg  string
}

func (e *StepError) Error() string { return fmt.Sprintf("step %q: %s", e.Step, e.Msg) }

// Step runs fn once and records its result under name. On a replay it
// returns the recorded result, or the recorded error as a *StepError, and fn
// does not run. An error is recorded like a result, so a step that wants
// retries makes them inside fn. A step that fails because ctx was cancelled is
// not recorded, since the engine stopping is not the step's outcome.
func Step[T any](ctx context.Context, x *Exec, name string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	en, done, err := x.claim(name)
	if err != nil {
		return zero, err
	}
	if done {
		return decode[T](en)
	}
	return runStep(ctx, x, name, fn)
}

func runStep[T any](ctx context.Context, x *Exec, name string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	v, ferr := fn(context.WithValue(ctx, keyCtx{}, x.id+"/"+name))
	if ferr != nil && ctx.Err() != nil {
		return zero, ferr
	}
	en := Entry{Kind: EntryStep, Name: name}
	if ferr != nil {
		en.Error = ferr.Error()
	} else if en.Value, ferr = json.Marshal(v); ferr != nil {
		return zero, fmt.Errorf("durable: step %q result: %w", name, ferr)
	}
	if err := x.append(ctx, en); err != nil {
		return zero, err
	}
	if en.Error != "" {
		return zero, &StepError{Step: name, Msg: en.Error}
	}
	return v, nil
}

func decode[T any](en Entry) (T, error) {
	var v T
	if en.Error != "" {
		return v, &StepError{Step: en.Name, Msg: en.Error}
	}
	if err := json.Unmarshal(en.Value, &v); err != nil {
		return v, fmt.Errorf("durable: step %q: decoding the recorded result: %w", en.Name, err)
	}
	return v, nil
}

// Future is a step started with Go.
type Future[T any] struct {
	done chan struct{}
	v    T
	err  error
}

// Get waits for the step and returns its result, or ctx's error if ctx ends
// first.
func (f *Future[T]) Get(ctx context.Context) (T, error) {
	select {
	case <-f.done:
		return f.v, f.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func (f *Future[T]) wait(ctx context.Context) error {
	_, err := f.Get(ctx)
	return err
}

// Waiter is a step started with Go, of any result type. All takes them.
type Waiter interface{ wait(context.Context) error }

// Go starts a step in parallel and returns at once. A replayed step returns
// its recorded result through the Future without running. Steps are found by
// name, so the order in which parallel steps finished does not matter on
// replay.
func Go[T any](ctx context.Context, x *Exec, name string, fn func(context.Context) (T, error)) *Future[T] {
	f := &Future[T]{done: make(chan struct{})}
	en, done, err := x.claim(name)
	switch {
	case err != nil:
		f.err = err
		close(f.done)
	case done:
		f.v, f.err = decode[T](en)
		close(f.done)
	default:
		x.wg.Add(1)
		go func() {
			defer x.wg.Done()
			defer close(f.done)
			f.v, f.err = runStep(ctx, x, name, fn)
		}()
	}
	return f
}

// All waits for every step and returns the first error among them, in
// argument order. It waits for all of them even after an error, so no step is
// left running when the workflow returns.
func All(ctx context.Context, fs ...Waiter) error {
	var first error
	for _, f := range fs {
		if err := f.wait(ctx); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Await returns the payload of the signal name. If the signal has not been
// recorded, it returns ErrWaiting, and the workflow should return that error
// unchanged so the run ends as StateWaiting.
func Await[T any](x *Exec, name string) (T, error) {
	var v T
	x.mu.Lock()
	en, ok := x.signals[name]
	if !ok {
		x.awaiting[name] = true
	}
	x.mu.Unlock()
	if !ok {
		return v, fmt.Errorf("%w: %q", ErrWaiting, name)
	}
	if err := json.Unmarshal(en.Value, &v); err != nil {
		return v, fmt.Errorf("durable: signal %q: %w", name, err)
	}
	return v, nil
}
