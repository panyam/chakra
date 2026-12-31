package exec

import (
	"os"
	"path"
	"strings"
)

// DefaultDenyEnv matches the names of variables that usually hold a
// credential, such as ANTHROPIC_API_KEY and GITHUB_TOKEN. A secret under
// another name, such as a password inside DATABASE_URL, still gets through.
var DefaultDenyEnv = []string{"*KEY*", "*TOKEN*", "*SECRET*", "*PASSWORD*", "*CREDENTIAL*"}

// commandEnv is the environment a command gets: this process's, without the
// variables that match Config.DenyEnv, and with the proxy's.
func (s *Source) commandEnv() []string {
	env := filterEnv(os.Environ(), s.denyEnv)
	if s.egress != nil {
		env = append(env, s.egress.env()...)
	}
	return env
}

func filterEnv(env, deny []string) []string {
	out := make([]string, 0, len(env))
next:
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		for _, pattern := range deny {
			// NewSource checked the patterns.
			if ok, _ := path.Match(strings.ToUpper(pattern), strings.ToUpper(name)); ok {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}
