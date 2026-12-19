package matrix

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/server"
)

// Model is one column of the table. A nil Provider is the stub column,
// which runs each case on its own Script.
type Model struct {
	Name     string
	Provider agent.Provider

	// Wire is the MCP wire the host speaks to each case's server, as
	// host.ServerConfig.Wire takes it. Empty means DefaultWire.
	Wire string
}

// DefaultWire is the wire a column gets when it names none: the stateless
// wire of the 2026-07-28 spec (SEP-2575).
const DefaultWire = "stateless"

func (m Model) wire() string {
	if m.Wire == "" {
		return DefaultWire
	}
	return m.Wire
}

// Columns gives each model a column per wire. With one wire, or none, the
// columns keep the models' names. With more, each is named "model/wire",
// such as "stub/legacy", in model order and then wire order.
func Columns(models []Model, wires []string) []Model {
	if len(wires) == 0 {
		return models
	}
	var out []Model
	for _, m := range models {
		for _, w := range wires {
			c := m
			c.Wire = w
			if len(wires) > 1 {
				c.Name = m.Name + "/" + w
			}
			out = append(out, c)
		}
	}
	return out
}

// Stub is the scripted column CI runs.
var Stub = Model{Name: "stub"}

// Cell is one case on one model.
type Cell struct {
	Passes, Runs int
	// Reason is why the most recent failed run failed. It is empty when
	// every run passed.
	Reason string
}

// Table holds a cell for every case and model, in their given order.
type Table struct {
	Cases  []string
	Models []string
	Cells  [][]Cell // [case][model]
}

// Run runs every case on every model, repeats times each. Each run gets a
// fresh server, a fresh code and, on the stub column, a fresh script, so
// no run can see another's state. An error is a harness failure, such as a
// case server that won't connect. A model that fails a case is a result,
// and goes in its cell.
func Run(ctx context.Context, cases []Case, models []Model, repeats int) (Table, error) {
	if repeats < 1 {
		repeats = 1
	}
	t := Table{Cells: make([][]Cell, len(cases))}
	for _, m := range models {
		t.Models = append(t.Models, m.Name)
	}
	for i, c := range cases {
		t.Cases = append(t.Cases, c.Name)
		t.Cells[i] = make([]Cell, len(models))
		for j, m := range models {
			for range repeats {
				pass, reason, err := runOnce(ctx, c, m)
				if err != nil {
					return t, fmt.Errorf("matrix: %s on %s: %w", c.Name, m.Name, err)
				}
				cell := &t.Cells[i][j]
				cell.Runs++
				if pass {
					cell.Passes++
				} else {
					cell.Reason = reason
				}
			}
		}
	}
	return t, nil
}

// runTimeout bounds one run, so a host that never answers fails the cell
// instead of hanging the table.
const runTimeout = 2 * time.Minute

func runOnce(ctx context.Context, c Case, m Model) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	code := newCode()
	fx := c.Fixture(code)
	ts := httptest.NewServer(fx.Server.Handler(server.WithStreamableHTTP(true)))
	defer ts.Close()

	cfg := &host.Config{
		Model:    host.ModelConfig{BaseURL: "http://unused", Model: m.Name},
		Servers:  []host.ServerConfig{{ID: "case", URL: ts.URL + "/mcp", Required: true, Wire: m.wire()}},
		Approval: &host.ApprovalConfig{Mode: "allow"},
	}
	if len(fx.Files) > 0 {
		dir, err := os.MkdirTemp("", "mcp-matrix-")
		if err != nil {
			return false, "", err
		}
		defer os.RemoveAll(dir)
		for name, body := range fx.Files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				return false, "", err
			}
		}
		cfg.Roots = []string{dir}
	}
	if c.Config != nil {
		c.Config(cfg)
	}
	p := m.Provider
	if p == nil {
		p = scripted{chakratest.NewStubProvider(c.Script(code)...)}
	}
	rec := &recorder{Provider: p}
	opts := []host.AppOption{host.WithProvider(rec)}
	if c.User != nil {
		opts = append(opts, host.WithElicitationUI(c.User))
	}
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), opts...)
	if err != nil {
		return false, "", fmt.Errorf("matrix: starting the host: %w", err)
	}
	defer app.Close()

	log := watch(ctx, app)
	if fx.Ready != nil {
		if err := fx.Ready(ctx, app); err != nil {
			return false, firstLine(err.Error()), nil
		}
	}
	o := log.turn(ctx, app, c.Task)
	if c.Then != "" && o.err == nil {
		if fx.Between != nil {
			if err := fx.Between(ctx, app); err != nil {
				return false, firstLine(err.Error()), nil
			}
		}
		o = log.turn(ctx, app, c.Then)
	}
	o.events = log.events()

	for _, ch := range c.checks(code, rec, p, fx) {
		if why := ch(o); why != "" {
			return false, why, nil
		}
	}
	return true, "", nil
}

// eventLog keeps every runner event and turn result the host emits.
type eventLog struct {
	mu     sync.Mutex
	evs    []agent.Event
	turns  []outcome
	notify chan struct{}
}

// watch subscribes to app's events until ctx ends.
func watch(ctx context.Context, app *host.App) *eventLog {
	l := &eventLog{notify: make(chan struct{}, 1)}
	ch := app.Subscribe(ctx)
	go func() {
		for ev := range ch {
			l.mu.Lock()
			switch ev.Kind {
			case host.HostRunnerEvent:
				l.evs = append(l.evs, ev.RunnerEvent)
			case host.HostTurnDone:
				l.turns = append(l.turns, outcome{turn: ev.Result})
			case host.HostTurnFailed:
				l.turns = append(l.turns, outcome{err: errors.New(ev.Err)})
			}
			l.mu.Unlock()
			select {
			case l.notify <- struct{}{}:
			default:
			}
		}
	}()
	return l
}

// turn runs one turn and returns its outcome once the host has reported it.
func (l *eventLog) turn(ctx context.Context, app *host.App, input string) outcome {
	l.mu.Lock()
	n := len(l.turns)
	l.mu.Unlock()
	err := app.RunTurn(ctx, input)
	for {
		l.mu.Lock()
		if len(l.turns) > n {
			o := l.turns[n]
			l.mu.Unlock()
			return o
		}
		l.mu.Unlock()
		select {
		case <-l.notify:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
			return outcome{err: err}
		}
	}
}

func (l *eventLog) events() []agent.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.evs)
}

// awaitEvent waits up to within for app to have emitted n events of kind,
// counting the replayed ones, for a Fixture's Ready or Between.
func awaitEvent(ctx context.Context, app *host.App, kind host.HostEventKind, n int, within time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	seen := 0
	for ev := range app.Subscribe(ctx) {
		if ev.Kind == kind {
			if seen++; seen == n {
				return nil
			}
		}
	}
	return fmt.Errorf("the host emitted %d %s event(s) in %s, want %d", seen, kind, within, n)
}

// scripted is the stub column's model. It reports every Part type, since a
// script reads nothing and the host should send it everything.
type scripted struct{ *chakratest.StubProvider }

// ProviderCapabilities reports images and audio in tool results.
func (scripted) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Media: []string{agent.PartImage, agent.PartAudio}}
}

// recorder keeps every request a case's model gets, for Case.Delivered.
type recorder struct {
	agent.Provider
	mu   sync.Mutex
	reqs []agent.ProviderRequest
}

func (r *recorder) note(req agent.ProviderRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
}

func (r *recorder) requests() []agent.ProviderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reqs)
}

func (r *recorder) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	r.note(req)
	return r.Provider.Stream(ctx, req)
}

func (r *recorder) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	r.note(req)
	return r.Provider.Generate(ctx, req)
}

// ProviderCapabilities reports the wrapped provider's.
func (r *recorder) ProviderCapabilities() agent.Capabilities { return agent.CapabilitiesOf(r.Provider) }

// StubFailed reports whether any case failed on a stub column, on any
// wire. That means the harness or the host broke, so the command exits
// non-zero.
func (t Table) StubFailed() bool {
	for j, name := range t.Models {
		if name != Stub.Name && !strings.HasPrefix(name, Stub.Name+"/") {
			continue
		}
		for i := range t.Cases {
			if c := t.Cells[i][j]; c.Passes < c.Runs {
				return true
			}
		}
	}
	return false
}

// Write prints the table, one row per case. A cell reads "pass", or
// "FAIL: <reason>", or "2/3: <reason>" when only some runs passed.
func (t Table) Write(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tw, "case\t"+strings.Join(t.Models, "\t"))
	for i, name := range t.Cases {
		cells := make([]string, len(t.Models))
		for j := range t.Models {
			cells[j] = t.Cells[i][j].String()
		}
		fmt.Fprintln(tw, name+"\t"+strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

func (c Cell) String() string {
	switch {
	case c.Runs > 0 && c.Passes == c.Runs:
		return "pass"
	case c.Runs == 1 || c.Passes == 0:
		return "FAIL: " + c.Reason
	default:
		return fmt.Sprintf("%d/%d: %s", c.Passes, c.Runs, c.Reason)
	}
}

var apiMessage = regexp.MustCompile(`"message"\s*:\s*"([^"]+)"`)

// shortErr keeps a provider error to one readable cell. An API error whose
// JSON body has a message, such as a 401, becomes the text before the body
// plus that message.
func shortErr(s string) string {
	s = firstLine(s)
	m := apiMessage.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	head := s
	if i := strings.IndexAny(head, "({"); i > 0 {
		head = head[:i]
	}
	return strings.TrimRight(strings.TrimSpace(head), ":") + ": " + m[1]
}
