package provider

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// defaultFailoverCooldown is how long the failover provider routes to the
// backup after a primary failure. After that it re-tries the primary.
const defaultFailoverCooldown = 30 * time.Second

// FailoverConfig assembles a Failover.
type FailoverConfig struct {
	// Primary is the preferred provider. Required.
	Primary agent.Provider

	// Backup takes over when the primary fails cleanly. Required, because a
	// failover wrapper with no backup is just the primary.
	Backup agent.Provider

	// Cooldown is how long the primary is benched after a failure. After
	// that, the next call re-tries it, which is lazy recovery. Zero means
	// 30s.
	Cooldown time.Duration

	// Logger receives failover transitions at Warn and recoveries at
	// Info, with structured attrs. Nil discards, because the agent module
	// never writes to process-global outputs (constraint A4).
	Logger *slog.Logger

	// now is injectable for tests; nil means time.Now.
	now func() time.Time
}

// ProviderHealth is the pollable failover snapshot. For the host it does the
// job of a connection-status endpoint.
type ProviderHealth struct {
	// Active is "primary" or "backup".
	Active string `json:"active"`

	// ConsecutiveFailures counts primary failures since its last success.
	ConsecutiveFailures int `json:"consecutiveFailures"`

	// LastError is the most recent primary failure, empty when healthy.
	LastError string `json:"lastError,omitempty"`

	// LastFailureAt is when the primary last failed (zero when never).
	LastFailureAt time.Time `json:"lastFailureAt,omitzero"`
}

// Failover fronts a primary and a backup Provider behind the plain
// Provider interface, so the Runner never knows failover exists. It behaves
// as follows.
//
//   - A call may fail CLEANLY on the primary, meaning the call itself errors
//     before any delta was delivered. Then it is transparently retried on
//     the backup, once. A stream that already emitted deltas is never
//     retried. The consumer observed partial output, and replaying could
//     re-run side effects downstream.
//   - After a primary failure, calls route to the backup until Cooldown
//     elapses. The next call after that re-tries the primary, which is lazy
//     recovery. StartReconciler adds an optional background probe.
//
// Safe for concurrent use.
type Failover struct {
	cfg FailoverConfig

	mu           sync.Mutex
	failures     int
	lastErr      error
	lastFailure  time.Time
	benchedUntil time.Time
}

// NewFailover validates cfg and returns the wrapper.
func NewFailover(cfg FailoverConfig) (*Failover, error) {
	if cfg.Primary == nil || cfg.Backup == nil {
		return nil, errors.New("agent: FailoverConfig requires Primary and Backup")
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = defaultFailoverCooldown
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	return &Failover{cfg: cfg}, nil
}

// Health returns the current snapshot.
func (f *Failover) Health() ProviderHealth {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := ProviderHealth{Active: "primary", ConsecutiveFailures: f.failures, LastFailureAt: f.lastFailure}
	if f.cfg.now().Before(f.benchedUntil) {
		h.Active = "backup"
	}
	if f.lastErr != nil {
		h.LastError = f.lastErr.Error()
	}
	return h
}

func (f *Failover) primaryBenched() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.now().Before(f.benchedUntil)
}

func (f *Failover) recordFailure(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures++
	f.lastErr = err
	f.lastFailure = f.cfg.now()
	f.benchedUntil = f.lastFailure.Add(f.cfg.Cooldown)
	f.cfg.Logger.Warn("provider failover: primary failed, routing to backup",
		"error", err.Error(),
		"consecutive_failures", f.failures,
		"cooldown", f.cfg.Cooldown.String())
}

func (f *Failover) recordRecovery() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failures > 0 {
		f.cfg.Logger.Info("provider failover: primary recovered", "after_failures", f.failures)
	}
	f.failures = 0
	f.lastErr = nil
	f.benchedUntil = time.Time{}
}

// Stream implements Provider. See the type doc for retry semantics. Stream
// wraps the primary stream to enforce the no-retry-after-deltas rule. So a
// mid-stream failure reaches the caller instead of restarting.
func (f *Failover) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if f.primaryBenched() {
		return f.cfg.Backup.Stream(ctx, req)
	}
	s, err := f.cfg.Primary.Stream(ctx, req)
	if err != nil {
		f.recordFailure(err)
		return f.cfg.Backup.Stream(ctx, req)
	}
	return &failoverStream{f: f, inner: s}, nil
}

// ProviderCapabilities reports what both Primary and Backup can send. Either
// may serve a call. Imagine a parameter that only one of them takes. It
// would be refused whenever the other one serves the call.
func (f *Failover) ProviderCapabilities() agent.Capabilities {
	return intersectCapabilities(agent.CapabilitiesOf(f.cfg.Primary), agent.CapabilitiesOf(f.cfg.Backup))
}

// Generate implements Provider with the same clean-failure retry.
func (f *Failover) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if f.primaryBenched() {
		return f.cfg.Backup.Generate(ctx, req)
	}
	resp, err := f.cfg.Primary.Generate(ctx, req)
	if err != nil {
		f.recordFailure(err)
		return f.cfg.Backup.Generate(ctx, req)
	}
	f.recordRecovery()
	return resp, nil
}

// StartReconciler probes the primary every interval while it is benched, so
// recovery does not wait for user traffic. probe is a cheap check that the
// caller supplies. Nil uses a one-token Generate against the primary. It
// returns a stop func, and it also stops when ctx ends.
func (f *Failover) StartReconciler(ctx context.Context, interval time.Duration, probe func(context.Context) error) (stop func()) {
	if probe == nil {
		probe = func(ctx context.Context) error {
			_, err := f.cfg.Primary.Generate(ctx, agent.ProviderRequest{
				Messages:  []agent.Message{{Role: agent.RoleUser, Text: "ping"}},
				MaxTokens: 1,
			})
			return err
		}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-t.C:
				if !f.primaryBenched() {
					continue
				}
				if probe(ctx) == nil {
					f.recordRecovery()
				}
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// failoverStream marks the primary healthy once its stream completes. It
// records a failure that happens after deltas flowed, without retrying.
type failoverStream struct {
	f         *Failover
	inner     agent.Stream
	delivered bool
}

// Recv implements Stream.
func (s *failoverStream) Recv() (agent.Delta, error) {
	d, err := s.inner.Recv()
	switch {
	case err == nil:
		s.delivered = true
		return d, nil
	case errors.Is(err, io.EOF):
		s.f.recordRecovery()
		return d, err
	default:
		// Bench the primary for future calls either way. This stream's
		// consumer must still see the error. After partial output, a
		// silent replay could re-run downstream side effects. Even before
		// output, the caller already holds this stream.
		s.f.recordFailure(err)
		return d, err
	}
}

// Close implements Stream.
func (s *failoverStream) Close() error { return s.inner.Close() }

// intersectCapabilities returns the capabilities both c and o can send.
func intersectCapabilities(c, o agent.Capabilities) agent.Capabilities {
	both := func(a, b []string) []string {
		var out []string
		for _, k := range a {
			if slices.Contains(b, k) {
				out = append(out, k)
			}
		}
		return out
	}
	return agent.Capabilities{
		Guided:      both(c.Guided, o.Guided),
		Seed:        c.Seed && o.Seed,
		Temperature: c.Temperature && o.Temperature,
		Penalties:   both(c.Penalties, o.Penalties),
		Effort:      both(c.Effort, o.Effort),
		Logprobs:    c.Logprobs && o.Logprobs,
		Media:       both(c.Media, o.Media),
	}
}
