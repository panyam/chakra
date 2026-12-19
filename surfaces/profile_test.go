package surfaces

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
)

func writeProfile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agentchat.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const twoConnections = `{"connections": {"active": "mini", "connections": {
	"mini": {"type": "openai", "model": "gpt-5.5-mini", "price": {"input": 0.25, "cachedInput": 0.025, "output": 2}},
	"local": {"type": "llamacpp"}
}}}`

// LiveModel reads a connection from an agentchat profile, and its Price
// prices the model.
func TestLiveModelReadsTheProfile(t *testing.T) {
	path := writeProfile(t, twoConnections)
	m, err := LiveModel(path, "mini")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "mini" || m.Provider == nil || !m.Live || m.Detail != "gpt-5.5-mini" || m.Prices["mini"].Input != 0.25 || m.Prices["mini"].Output != 2 {
		t.Errorf("mini = %+v", m)
	}
	if c := m.Prices["mini"].CachedInput; c == nil || *c != 0.025 {
		t.Errorf("mini's cached rate = %v, want 0.025", c)
	}
	if m, err := LiveModel(path, "local"); err != nil || m.Prices != nil {
		t.Errorf("local = %+v, %v; want a model with no prices", m, err)
	}
}

func TestLiveModelNamesTheConnectionsItHas(t *testing.T) {
	_, err := LiveModel(writeProfile(t, twoConnections), "sonnet5.5")
	if err == nil || !strings.Contains(err.Error(), `"sonnet5.5"`) || !strings.Contains(err.Error(), "local, mini") {
		t.Errorf("err = %v, want it to name sonnet5.5 and list local, mini", err)
	}
}

func TestLiveModelActiveUsesTheProfilesActiveConnection(t *testing.T) {
	path := writeProfile(t, twoConnections)
	for _, name := range []string{"active", "1"} {
		m, err := LiveModel(path, name)
		if err != nil || m.Name != "mini" {
			t.Errorf("LiveModel(%q) = %q, %v; want the active connection, mini", name, m.Name, err)
		}
	}
}

// An anthropic connection runs on Anthropic's SDK, as it does in agentchat,
// so a ladder can ask it for an effort (#403).
func TestLiveModelBuildsAnthropicOnTheSDK(t *testing.T) {
	t.Setenv("TEST_ANTHROPIC_KEY", "test-key")
	path := writeProfile(t, `{"connections": {"connections": {"haiku": {"type": "anthropic", "model": "claude-haiku-5-5", "apiKeyEnv": "TEST_ANTHROPIC_KEY", "maxTokens": 1000}}}}`)
	m, err := LiveModel(path, "haiku")
	if err != nil {
		t.Fatal(err)
	}
	if efforts := agent.CapabilitiesOf(m.Provider).Effort; !slices.Contains(efforts, agent.EffortHigh) || !slices.Contains(efforts, "max") {
		t.Errorf("efforts = %v, want the SDK provider's, with high and max", efforts)
	}
}

func TestConnectionsListsTheProfileByName(t *testing.T) {
	cs, err := Connections(writeProfile(t, twoConnections))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Name != "local" || cs[1].Name != "mini" || cs[1].Model != "gpt-5.5-mini" || cs[1].Price == nil {
		t.Errorf("connections = %+v, want local then mini, with mini's model and price", cs)
	}
	if _, err := Connections(filepath.Join(t.TempDir(), "none.json")); err == nil || !strings.Contains(err.Error(), "none.json") {
		t.Errorf("a missing profile: %v", err)
	}
}
