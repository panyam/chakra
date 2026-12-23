package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// mcpJSONServer is one entry of an mcp.json file's mcpServers object.
// Fields other tools add are ignored.
type mcpJSONServer struct {
	Type          string            `json:"type"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers"`
	Description   string            `json:"description"`
	AllowedTools  []string          `json:"allowedTools"`
	ExcludedTools []string          `json:"excludedTools"`
}

// ServersFromMCPJSON reads the mcp.json shape many tools share:
//
//	{"mcpServers": {
//	  "github": {"command": "npx", "args": ["-y", "server-github"],
//	             "env": {"GITHUB_TOKEN": "${GITHUB_TOKEN}"}},
//	  "docs":   {"type": "http", "url": "https://example.com/mcp",
//	             "headers": {"X-Api-Key": "${DOCS_KEY}"},
//	             "allowedTools": ["search"]}}}
//
// Each entry becomes a ServerConfig whose ID is the entry's name, sorted by
// name, since a JSON object has no order. An entry sets exactly one of
// command (stdio) and url (HTTP). type is optional, and when present it
// must be stdio, http or streamable-http and match the one that is set.
// Legacy SSE servers ("sse") are refused. headers go only with url, and
// args and env only with command. allowedTools and excludedTools map to
// Allow and Deny, and an entry sets at most one of them. description goes
// on ServerConfig.Description. ${NAME} in env and headers values is kept
// as written, and NewApp expands it. Every error names the entry.
func ServersFromMCPJSON(data []byte) ([]ServerConfig, error) {
	var file struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("mcp.json: %w", err)
	}
	if file.MCPServers == nil {
		return nil, errors.New("mcp.json: no mcpServers object")
	}
	names := make([]string, 0, len(file.MCPServers))
	for name := range file.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ServerConfig, 0, len(names))
	for _, name := range names {
		var e mcpJSONServer
		if err := json.Unmarshal(file.MCPServers[name], &e); err != nil {
			return nil, fmt.Errorf("mcp.json: server %q: %w", name, err)
		}
		sc, err := e.serverConfig(name)
		if err != nil {
			return nil, fmt.Errorf("mcp.json: server %q: %w", name, err)
		}
		out = append(out, sc)
	}
	return out, nil
}

func (e mcpJSONServer) serverConfig(name string) (ServerConfig, error) {
	if name == "" {
		return ServerConfig{}, errors.New("the name is empty")
	}
	switch {
	case e.Command == "" && e.URL == "":
		return ServerConfig{}, errors.New("set command or url")
	case e.Command != "" && e.URL != "":
		return ServerConfig{}, errors.New("set command or url, not both")
	}
	switch e.Type {
	case "":
	case "stdio":
		if e.Command == "" {
			return ServerConfig{}, errors.New(`type "stdio" needs command`)
		}
	case "http", "streamable-http":
		if e.URL == "" {
			return ServerConfig{}, fmt.Errorf("type %q needs url", e.Type)
		}
	case "sse":
		return ServerConfig{}, errors.New(`type "sse" is not supported; use a streamable HTTP url`)
	default:
		return ServerConfig{}, fmt.Errorf("type %q: want stdio, http or streamable-http", e.Type)
	}
	switch {
	case e.Command != "" && len(e.Headers) > 0:
		return ServerConfig{}, errors.New("headers apply to a url server, not a command")
	case e.URL != "" && (len(e.Args) > 0 || len(e.Env) > 0):
		return ServerConfig{}, errors.New("args and env apply to a command server, not a url")
	case e.AllowedTools != nil && e.ExcludedTools != nil:
		return ServerConfig{}, errors.New("set allowedTools or excludedTools, not both")
	case e.AllowedTools != nil && len(e.AllowedTools) == 0:
		return ServerConfig{}, errors.New("allowedTools is empty; leave it out for every tool")
	case e.ExcludedTools != nil && len(e.ExcludedTools) == 0:
		return ServerConfig{}, errors.New("excludedTools is empty; leave it out to exclude none")
	}
	return ServerConfig{
		ID:          name,
		Description: e.Description,
		URL:         e.URL,
		Headers:     e.Headers,
		Command:     e.Command,
		Args:        e.Args,
		Env:         e.Env,
		Allow:       e.AllowedTools,
		Deny:        e.ExcludedTools,
	}, nil
}
