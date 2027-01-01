package surfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// SavedRequest is one model call's exact request, as a RequestSaver wrote it.
// A replay can send it again, or a changed copy (#769).
type SavedRequest struct {
	// N counts the run's model calls from 1, sub-agents' included.
	N    int       `json:"n"`
	Time time.Time `json:"time"`
	// Model is the connection's model.
	Model   string                `json:"model"`
	Request agent.ProviderRequest `json:"request"`
}

// RequestSaver writes each model call's request to a file of its own. The
// files have the conversation, and every file the agent read, in plain text.
// They have no API key, since a key is never part of a request.
type RequestSaver struct {
	dir string
	mu  sync.Mutex
	n   int
	err error
}

// NewRequestSaver saves to dir, which it creates. It refuses a directory with
// saved requests in it, so two runs can't mix.
func NewRequestSaver(dir string) (*RequestSaver, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	old, err := savedFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(old) > 0 {
		return nil, fmt.Errorf("%s already has saved requests; give an empty directory", dir)
	}
	return &RequestSaver{dir: dir}, nil
}

// Option makes every connection of an App save its requests. It builds the
// connections as BuildApp does, and an App without connections ignores it.
func (s *RequestSaver) Option() host.AppOption {
	return host.WithProviderBuilder(func(conn host.ConnectionConfig) (agent.Provider, error) {
		p, err := ConnectionTypes().Build(conn)
		if err != nil {
			return nil, err
		}
		return &savingProvider{Provider: p, saver: s, model: conn.Model}, nil
	})
}

// Err is the first failure to write a request. A failed write doesn't stop
// the run.
func (s *RequestSaver) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *RequestSaver) save(model string, req agent.ProviderRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	b, err := json.Marshal(SavedRequest{N: s.n, Time: time.Now().UTC(), Model: model, Request: req})
	if err == nil {
		err = os.WriteFile(filepath.Join(s.dir, fmt.Sprintf("%04d.json", s.n)), b, 0o600)
	}
	if err != nil && s.err == nil {
		s.err = fmt.Errorf("saving request %d: %w", s.n, err)
	}
}

type savingProvider struct {
	agent.Provider
	saver *RequestSaver
	model string
}

func (p *savingProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	p.saver.save(p.model, req)
	return p.Provider.Stream(ctx, req)
}

func (p *savingProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	p.saver.save(p.model, req)
	return p.Provider.Generate(ctx, req)
}

// ProviderCapabilities is the wrapped provider's.
func (p *savingProvider) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(p.Provider)
}

// LoadSavedRequests reads every request in dir, in the order they were sent.
func LoadSavedRequests(dir string) ([]SavedRequest, error) {
	paths, err := savedFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("%s has no saved requests", dir)
	}
	out := make([]SavedRequest, 0, len(paths))
	for _, p := range paths {
		r, err := loadSavedRequest(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N < out[j].N })
	return out, nil
}

func savedFiles(dir string) ([]string, error) {
	return filepath.Glob(filepath.Join(dir, "[0-9]*.json"))
}

func loadSavedRequest(path string) (SavedRequest, error) {
	var r SavedRequest
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	// The schemas are decoded a second time as raw JSON. A Go map would sort
	// their keys, and the model would read them in another order.
	var raw struct {
		Request struct {
			Tools []struct {
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
		} `json:"request"`
	}
	if err := errors.Join(json.Unmarshal(b, &r), json.Unmarshal(b, &raw)); err != nil {
		return r, err
	}
	if r.N == 0 || len(r.Request.Messages) == 0 {
		return r, errors.New("not a saved request")
	}
	for i := range r.Request.Tools {
		r.Request.Tools[i].InputSchema = raw.Request.Tools[i].InputSchema
	}
	return r, nil
}
