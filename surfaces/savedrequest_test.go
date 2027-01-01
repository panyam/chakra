package surfaces

import (
	"encoding/json"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func TestALoadedRequestKeepsItsSchemasKeyOrder(t *testing.T) {
	dir := t.TempDir()
	s, err := NewRequestSaver(dir)
	if err != nil {
		t.Fatal(err)
	}
	schema := `{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"string"}}}`
	s.save("m", agent.ProviderRequest{
		Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}},
		Tools:    []core.ToolDef{{Name: "t", InputSchema: json.RawMessage(schema)}},
	})
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSavedRequests(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(got[0].Request.Tools[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), schema) {
		t.Errorf("schema = %s, want %s", b, schema)
	}
}
