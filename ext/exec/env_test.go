package exec

import (
	"slices"
	"strings"
	"testing"
)

func TestFilterEnv(t *testing.T) {
	env := []string{"PATH=/bin", "ANTHROPIC_API_KEY=a", "GITHUB_TOKEN=b", "db_password=c", "AWS_SECRET_ACCESS_KEY=d", "GOFLAGS=-tags=API_KEY"}
	if got, want := filterEnv(env, DefaultDenyEnv), []string{"PATH=/bin", "GOFLAGS=-tags=API_KEY"}; !slices.Equal(got, want) {
		t.Errorf("default: %v, want %v", got, want)
	}
	if got := filterEnv(env, nil); !slices.Equal(got, env) {
		t.Errorf("nothing denied: %v", got)
	}
}

// Every way to run a command hides the keys, the escalated one included.
func TestCommandsDoNotInheritKeys(t *testing.T) {
	t.Setenv("PROBE_API_KEY", "sk-probe")
	t.Setenv("PROBE_PLAIN", "seen")
	for name, deny := range map[string][]string{"default": nil, "off": {}} {
		src, err := NewSource(Config{
			Roots:    []string{workspace(t)},
			Sandbox:  &stubSandbox{name: "stub"},
			DenyEnv:  deny,
			Commands: []CommandSpec{{Name: "env", Argv: []string{"env"}, Description: "Print the environment."}},
			Shell:    &ShellConfig{Processes: &ProcessConfig{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		outs := map[string]string{"run_env": call(t, src, "run_env", nil)}
		outs["shell"], _ = callAll(t, src, map[string]any{"command": []any{"env"}})
		outs["escalated"], _ = callAll(t, src, map[string]any{"command": []any{"env"}, "escalate": true, "justification": "test"})
		outs["exec_command"], _ = callProc(t, src, ExecCommandTool, map[string]any{"cmd": "env"})
		for tool, out := range outs {
			if !strings.Contains(out, "PROBE_PLAIN=seen") {
				t.Errorf("%s, %s: a plain variable is missing", name, tool)
			}
			if got := strings.Contains(out, "sk-probe"); got != (name == "off") {
				t.Errorf("%s, %s: the key is in the environment = %v", name, tool, got)
			}
		}
	}
}

func TestDenyEnvRefusesABadPattern(t *testing.T) {
	_, err := NewSource(Config{Roots: []string{workspace(t)}, Shell: &ShellConfig{}, Sandbox: &stubSandbox{name: "stub"}, DenyEnv: []string{"["}})
	if err == nil || !strings.Contains(err.Error(), "DenyEnv") {
		t.Errorf("err = %v, want one that says DenyEnv", err)
	}
}
