package surfaces

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/panyam/chakra/connection"
	"github.com/panyam/chakra/eval"
)

// Connection is one connection in an agentchat profile, as Connections
// lists it.
type Connection struct {
	Name string
	connection.Config
}

// Connections lists the connections in the agentchat profile at path,
// sorted by name. A missing or unreadable file is an error that names path.
func Connections(path string) ([]Connection, error) {
	m, _, err := readProfile(path)
	if err != nil {
		return nil, err
	}
	var out []Connection
	for _, name := range slices.Sorted(maps.Keys(m)) {
		out = append(out, Connection{Name: name, Config: m[name]})
	}
	return out, nil
}

// LiveModel builds the model for the connection called name in the agentchat
// profile at path, the way agentchat builds it (ConnectionTypes). So an
// anthropic connection runs on Anthropic's SDK and takes an effort. The
// connection's Price, when it has one, prices the model, cached-input rate
// included. "active", or "1", names the profile's active connection, so
// LIVE=1 means "on whatever the profile is set to". A name the profile lacks
// is an error that lists the names it has.
func LiveModel(path, name string) (eval.Model, error) {
	m, active, err := readProfile(path)
	if err != nil {
		return eval.Model{}, err
	}
	if name == "active" || name == "1" {
		if active == "" {
			return eval.Model{}, fmt.Errorf("surfaces: %s sets no active connection. Name one of %s", path, strings.Join(slices.Sorted(maps.Keys(m)), ", "))
		}
		name = active
	}
	c, ok := m[name]
	if !ok {
		return eval.Model{}, fmt.Errorf("surfaces: %s has no connection %q. It has %s", path, name, strings.Join(slices.Sorted(maps.Keys(m)), ", "))
	}
	p, err := ConnectionTypes().Build(c)
	if err != nil {
		return eval.Model{}, fmt.Errorf("surfaces: connection %q: %w", name, err)
	}
	model := eval.Model{Provider: p, Name: name, Live: true, Detail: detail(c)}
	if c.Price != nil {
		model.Prices = eval.Prices{name: *c.Price}
	}
	return model, nil
}

// readProfile reads the connections of the agentchat profile at path, and
// the name of its active one.
func readProfile(path string) (map[string]connection.Config, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("surfaces: reading the profile: %w", err)
	}
	var cfg struct {
		Connections struct {
			Active      string                       `json:"active"`
			Connections map[string]connection.Config `json:"connections"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, "", fmt.Errorf("surfaces: %s: %w", path, err)
	}
	return cfg.Connections.Connections, cfg.Connections.Active, nil
}

// detail is the exact model and effort c pins, for eval.Model.Detail.
func detail(c connection.Config) string {
	d := c.Model
	if c.ReasoningEffort != "" {
		d += ", effort " + c.ReasoningEffort
	}
	return d
}
