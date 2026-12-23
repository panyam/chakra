package host

import (
	"net/http"
	"regexp"

	"github.com/panyam/mcpkit/client"
)

// envRef matches one environment reference in a header or env value, such
// as ${GITHUB_TOKEN}. No other form is substituted.
var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// resolveRefs returns values with each ${NAME} replaced by the variable's
// value from getenv. missing names a variable that is unset or empty, and
// the result is nil then. The values never leave this function except
// in the returned map, so a caller can name a missing variable without ever
// handling a secret.
func resolveRefs(values map[string]string, getenv func(string) string) (resolved map[string]string, missing string) {
	if len(values) == 0 {
		return nil, ""
	}
	resolved = make(map[string]string, len(values))
	for name, value := range values {
		var unset string
		resolved[name] = envRef.ReplaceAllStringFunc(value, func(ref string) string {
			v := getenv(envRef.FindStringSubmatch(ref)[1])
			if v == "" && unset == "" {
				unset = envRef.FindStringSubmatch(ref)[1]
			}
			return v
		})
		if unset != "" {
			return nil, unset
		}
	}
	return resolved, ""
}

// headerOption sends headers on every HTTP request to the server. mcpkit
// applies auth after it, so an auth block's Authorization wins over a
// header of the same name.
func headerOption(headers map[string]string) client.ClientOption {
	return client.WithModifyRequest(func(r *http.Request) {
		for name, value := range headers {
			r.Header.Set(name, value)
		}
	})
}
