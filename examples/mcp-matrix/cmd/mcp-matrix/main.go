// Command mcp-matrix prints which MCP features each model can use. With no
// -live it runs the stub column only, as CI does.
//
//	go run ./cmd/mcp-matrix -live "gemini qwen-local" -repeats 3 -wire "stateless legacy"
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/panyam/chakra/connection"
	matrix "github.com/panyam/chakra/examples/mcp-matrix"
	"github.com/panyam/chakra/surfaces"
)

func main() {
	live := flag.String("live", "", "space- or comma-separated connection names from -profile, one column each")
	profile := flag.String("profile", os.ExpandEnv("$HOME/.agentchat/exercise-agents.json"), "an agentchat config whose connections -live names")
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
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mcp-matrix: reading the profile: %w", err)
	}
	var cfg struct {
		Connections struct {
			Connections map[string]connection.Config `json:"connections"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("mcp-matrix: %s: %w", path, err)
	}
	conns := cfg.Connections.Connections
	var out []matrix.Model
	for _, name := range names {
		c, ok := conns[name]
		if !ok {
			return nil, fmt.Errorf("mcp-matrix: %s has no connection %q. It has %s", path, name,
				strings.Join(slices.Sorted(maps.Keys(conns)), ", "))
		}
		p, err := surfaces.ConnectionTypes().Build(c)
		if err != nil {
			return nil, fmt.Errorf("mcp-matrix: connection %q: %w", name, err)
		}
		out = append(out, matrix.Model{Name: name, Provider: p})
	}
	return out, nil
}
