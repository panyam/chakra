package matrix

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
)

// Model is one column of the table. A nil Provider is the stub column,
// which runs each case on its own Script.
type Model struct {
	Name     string
	Provider agent.Provider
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

func runOnce(ctx context.Context, c Case, m Model) (bool, string, error) {
	code := newCode()
	cl, stop, err := connect(ctx, c.Server(code))
	if err != nil {
		return false, "", err
	}
	defer stop()
	p := m.Provider
	if p == nil {
		p = scripted{chakratest.NewStubProvider(c.Script(code)...)}
	}
	rec := &recorder{Provider: p}
	suite := eval.Suite{
		Config:    agent.RunnerConfig{Provider: rec},
		Cases:     []eval.SuiteCase{c.suiteCase(agent.NewClientSource(cl, agent.WithResourceTools(nil)), code)},
		ModelName: m.Name,
		Live:      m.Provider != nil,
	}
	r := suite.Run(ctx).Cases[0]
	why := reason(r)
	if c.Delivered != nil && calledOK(r) {
		if missing := c.Delivered(code, rec.requests(), agent.CapabilitiesOf(p)); missing != "" {
			return false, missing, nil
		}
	}
	return r.Pass, why, nil
}

// calledOK reports whether r's tool-call score passed. A model that never
// called the tool fails for that reason, before any check on delivery.
func calledOK(r eval.CaseReport) bool {
	for _, s := range r.Scores {
		if s.Name == "called" {
			return s.Pass
		}
	}
	return false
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

// reason is the first thing that went wrong in r. A turn error comes
// before the scores: a model call that failed, on a bad API key say, would
// otherwise read as a model that never called the tool.
func reason(r eval.CaseReport) string {
	if r.RunErr != "" {
		return firstLine(r.RunErr)
	}
	if r.TurnErr != "" {
		return shortErr(r.TurnErr)
	}
	for _, s := range r.Scores {
		if !s.Pass {
			return s.Detail
		}
	}
	return ""
}

// StubFailed reports whether any case failed on the stub column. That
// means the harness or the host broke, so the command exits non-zero.
func (t Table) StubFailed() bool {
	for j, name := range t.Models {
		if name != Stub.Name {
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
