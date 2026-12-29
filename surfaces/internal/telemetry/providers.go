package telemetry

import (
	"context"
	"log/slog"

	"github.com/panyam/mcpkit/core"
)

// Providers are a process's tracer, meter and logger. Every App in the
// process shares them.
type Providers struct {
	Tracer core.TracerProvider
	Meter  core.MeterProvider
	Logger *slog.Logger

	shutdown []ShutdownFunc
}

// Setup builds all three from the same options. With no exporter they do
// nothing. The caller calls Shutdown before it exits, which sends what is
// still buffered.
func Setup(ctx context.Context, opts ...SetupOption) (*Providers, error) {
	p := &Providers{}
	var stop ShutdownFunc
	var err error
	if p.Tracer, stop, err = SetupTelemetry(ctx, opts...); err != nil {
		return nil, err
	}
	p.shutdown = append(p.shutdown, stop)
	if p.Meter, stop, err = SetupMeter(ctx, opts...); err != nil {
		p.Shutdown(ctx)
		return nil, err
	}
	p.shutdown = append(p.shutdown, stop)
	if p.Logger, stop, err = SetupLogs(ctx, opts...); err != nil {
		p.Shutdown(ctx)
		return nil, err
	}
	p.shutdown = append(p.shutdown, stop)
	return p, nil
}

// Shutdown stops the three, last one first. An exporter that can't reach its
// endpoint loses what it held, and the surface exits anyway.
func (p *Providers) Shutdown(ctx context.Context) {
	for i := len(p.shutdown) - 1; i >= 0; i-- {
		_ = p.shutdown[i](ctx)
	}
}
