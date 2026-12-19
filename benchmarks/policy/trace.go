package main

import (
	"context"
	"fmt"
	"io"
	"os"

	mcpotel "github.com/panyam/mcpkit/ext/otel"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// tracing gives each policy arm its own OTel TracerProvider (#563). Every
// span goes to one file as JSON, and each arm's spans also stay in memory,
// so the exercise can count the agent.tool spans that have a decision.
type tracing struct {
	file      *os.File
	exporters map[string]*tracetest.InMemoryExporter
	providers []*sdktrace.TracerProvider
}

func newTracing(path string) (*tracing, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &tracing{file: f, exporters: map[string]*tracetest.InMemoryExporter{}}, nil
}

// provider returns arm's TracerProvider.
func (t *tracing) provider(arm string) (*mcpotel.Provider, error) {
	toFile, err := stdouttrace.New(stdouttrace.WithWriter(t.file))
	if err != nil {
		return nil, err
	}
	mem := tracetest.NewInMemoryExporter()
	t.exporters[arm] = mem
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(toFile), sdktrace.WithSyncer(mem))
	t.providers = append(t.providers, tp)
	return mcpotel.NewProvider(tp), nil
}

// decided counts an arm's agent.tool spans, and those with a decision.
func (t *tracing) decided(arm string) (withDecision, tools int) {
	mem, ok := t.exporters[arm]
	if !ok {
		return 0, 0
	}
	for _, s := range mem.GetSpans() {
		if s.Name != "agent.tool" {
			continue
		}
		tools++
		for _, a := range s.Attributes {
			if string(a.Key) == "agent.policy.allow" {
				withDecision++
				break
			}
		}
	}
	return withDecision, tools
}

// print writes one line per policy arm.
func (t *tracing) print(w io.Writer, arms []string) {
	for _, arm := range arms {
		n, of := t.decided(arm)
		fmt.Fprintf(w, "%s: %d of %d agent.tool spans have a policy decision\n", arm, n, of)
	}
}

func (t *tracing) close() error {
	for _, tp := range t.providers {
		tp.Shutdown(context.Background())
	}
	return t.file.Close()
}
