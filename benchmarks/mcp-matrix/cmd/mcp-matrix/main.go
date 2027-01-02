// Command mcp-matrix prints which MCP features each model can use. With no
// -live it runs the stub column only, as CI does.
//
//	go run ./cmd/mcp-matrix -live "gemini qwen-local" -repeats 3 -wire "stateless legacy"
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	matrix "github.com/panyam/chakra/benchmarks/mcp-matrix"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/profiles"
)

func main() {
	live := flag.String("live", "", "space- or comma-separated connection names from -profile, one column each")
	profile := flag.String("profile", profiles.File("exercise-agents.json"), "an agentchat config whose connections -live names")
	repeats := flag.Int("repeats", 1, "runs per cell")
	wires := flag.String("wire", matrix.DefaultWire, "space- or comma-separated MCP wires (stateless, legacy, adaptive), a column each per model")
	flag.Parse()
	matrix.Setup()

	models := []matrix.Model{matrix.Stub}
	if names := split(*live); len(names) > 0 {
		ms, err := liveModels(*profile, names)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		models = append(models, ms...)
	}

	t, err := matrix.Run(context.Background(), matrix.Cases(), matrix.Columns(models, split(*wires)), *repeats)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_ = t.Write(os.Stdout)
	if t.StubFailed() {
		fmt.Fprintln(os.Stderr, "mcp-matrix: a case failed on the stub column, so the harness or the host is broken")
		os.Exit(1)
	}
}

// split reads a space- or comma-separated flag.
func split(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
}

// liveModels builds a column for each named connection in the agentchat
// config at path, the way agentchat builds it.
func liveModels(path string, names []string) ([]matrix.Model, error) {
	var out []matrix.Model
	for _, name := range names {
		m, err := surfaces.LiveModel(path, name)
		if err != nil {
			return nil, fmt.Errorf("mcp-matrix: %w", err)
		}
		out = append(out, matrix.Model{Name: name, Provider: m.Provider})
	}
	return out, nil
}
