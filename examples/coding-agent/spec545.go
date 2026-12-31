package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// #545: request headers with env references on an MCP server entry, and a
// deny list beside allow.

const (
	q545Headers  = "sent on every request to a `URL` server"
	q545Missing  = "A missing or empty variable skips that server, and the log names the variable, not its value."
	q545Deny     = "hides tools by their exact, unprefixed names"
	q545Both     = "`Allow` and `Deny` are mutually exclusive"
	q545Empty    = `an empty list is an error rather than meaning "all"`
	q545Unknown  = "An unknown tool name in `Allow` or `Deny` is logged"
	q545NoSubst  = "Substitution does not apply to `URL`, `Command` or `Args`."
	specSecret   = "s3cret-9f41"
	specSecretEV = "SPEC_KEY=" + specSecret
)

// server545 is a config whose one server entry has extra fields.
func server545(extra string) string {
	return `{"servers": [{"id": "test", "url": "{mcp}", ` + extra + `}]}`
}

var lookupTool = []SpecTool{{Name: "lookup", Result: "found", ReadOnly: true}}

// offered fails unless every model request offers the tools in want and none
// of those in hidden.
func offered(r Run, want, hidden []string) error {
	if len(r.Requests) == 0 {
		return fmt.Errorf("the model got no request: %s", firstLine(r.Stderr))
	}
	for _, req := range r.Requests {
		for _, t := range want {
			if !slices.Contains(req.Tools, t) {
				return fmt.Errorf("request %d doesn't offer %s", req.N, t)
			}
		}
		for _, t := range hidden {
			if slices.Contains(req.Tools, t) {
				return fmt.Errorf("request %d offers %s, want it hidden", req.N, t)
			}
		}
	}
	return nil
}

// refusedConfig fails unless agentchat stopped before it called the model.
func refusedConfig(r Run) error {
	if r.Exit == 0 || len(r.Requests) > 0 {
		return fmt.Errorf("agentchat ran on the config (exit %d, %d model requests), want an error", r.Exit, len(r.Requests))
	}
	return nil
}

// headerEverywhere fails unless every request the server got has the header.
func headerEverywhere(r Run, name, want string) error {
	if len(r.MCP) == 0 {
		return fmt.Errorf("the server got no request")
	}
	for i, m := range r.MCP {
		if got := m.Header.Get(name); got != want {
			return fmt.Errorf("server request %d (%s): %s is %q, want %q", i+1, m.Method, name, got, want)
		}
	}
	return nil
}

// leaks returns the first place agentchat wrote secret, or "". The runner's
// own logs of the server's requests don't count.
func leaks(r Run, secret string) string {
	if strings.Contains(r.Output(), secret) {
		return "agentchat's output"
	}
	found := ""
	filepath.WalkDir(r.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "mcp.jsonl" || found != "" {
			return nil
		}
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), secret) {
			found = d.Name()
		}
		return nil
	})
	return found
}

func skipsServer(r Run) error {
	if len(r.MCP) > 0 {
		return fmt.Errorf("the server got %d requests, want it skipped", len(r.MCP))
	}
	if !strings.Contains(r.Output(), "SPEC_MISSING") {
		return fmt.Errorf("no output names SPEC_MISSING")
	}
	if len(r.Requests) == 0 {
		return fmt.Errorf("the turn didn't run without the server: %s", firstLine(r.Stderr))
	}
	return nil
}

func namesUnknown(r Run) error {
	if !strings.Contains(r.Output(), "lokup") {
		return fmt.Errorf("no output names the unknown tool lokup")
	}
	return nil
}

// filterNames are the names the filter fuzzer uses. The server never lists
// the last two.
var filterNames = []string{"look", "lookup", "look_up", "find", "finder", "lokup", "fnid"}

// wantFilter is the reference model for allow and deny: the tools the model
// is offered, and the listed names the server doesn't have. ok is false when
// the config is refused, for both lists or an empty one.
func wantFilter(in input) (offered, unknown []string, ok bool) {
	var c struct {
		Servers []struct{ Allow, Deny *[]string }
	}
	json.Unmarshal([]byte(in.Config), &c)
	allow, deny := c.Servers[0].Allow, c.Servers[0].Deny
	if allow != nil && deny != nil || allow != nil && len(*allow) == 0 || deny != nil && len(*deny) == 0 {
		return nil, nil, false
	}
	served := []string{"echo"}
	for _, t := range in.Tools {
		served = append(served, t.Name)
	}
	for _, n := range served {
		if (allow == nil || slices.Contains(*allow, n)) && (deny == nil || !slices.Contains(*deny, n)) {
			offered = append(offered, n)
		}
	}
	for _, list := range []*[]string{allow, deny} {
		if list == nil {
			continue
		}
		for _, n := range *list {
			if !slices.Contains(served, n) {
				unknown = append(unknown, n)
			}
		}
	}
	slices.Sort(offered)
	return offered, unknown, true
}

var headerRef = regexp.MustCompile(`\$\{(\w+)\}`)

// wantHeader is the reference model for a header's value: each ${NAME}
// becomes the variable's value. missing lists the unset and empty ones, and
// any of those skips the server.
func wantHeader(in input) (value string, missing []string) {
	var c struct {
		Servers []struct{ Headers map[string]string }
	}
	json.Unmarshal([]byte(in.Config), &c)
	value = headerRef.ReplaceAllStringFunc(c.Servers[0].Headers["X-Spec-Key"], func(ref string) string {
		name := headerRef.FindStringSubmatch(ref)[1]
		for _, kv := range in.Env {
			if v, ok := strings.CutPrefix(kv, name+"="); ok && v != "" {
				return v
			}
		}
		missing = append(missing, name)
		return ""
	})
	return value, missing
}

var spec545 = Spec{
	Issue: 545,
	Cases: []Case{
		{
			ID:     "header-reaches-server",
			Source: Issue(q545Headers),
			Config: server545(`"headers": {"X-Spec-Key": "Bearer ${SPEC_KEY}", "X-Plain": "as-is"}`),
			Env:    []string{specSecretEV},
			Script: []SpecReply{Call("echo", echoHi), Text("done")},
			Check: func(r Run) error {
				if err := headerEverywhere(r, "X-Spec-Key", "Bearer "+specSecret); err != nil {
					return err
				}
				return headerEverywhere(r, "X-Plain", "as-is")
			},
		},
		{
			ID:     "header-value-never-kept",
			Source: Issue("is never logged or stored"),
			Config: server545(`"headers": {"X-Spec-Key": "${SPEC_KEY}"}`),
			Env:    []string{specSecretEV},
			Args:   []string{"--session-store", "sqlite://{dir}/session.db"},
			Script: []SpecReply{Call("echo", echoHi), Text("done")},
			Check: func(r Run) error {
				if err := headerEverywhere(r, "X-Spec-Key", specSecret); err != nil {
					return err
				}
				if where := leaks(r, specSecret); where != "" {
					return fmt.Errorf("the header's value is in %s", where)
				}
				return nil
			},
		},
		{
			ID:     "unset-variable-skips-server",
			Source: Issue(q545Missing),
			Config: server545(`"headers": {"X-Spec-Key": "${SPEC_MISSING}"}`),
			Script: []SpecReply{Text("done")},
			Stdin:  "go\n",
			Check:  skipsServer,
		},
		{
			ID:     "empty-variable-skips-server",
			Source: Issue(q545Missing),
			Config: server545(`"headers": {"X-Spec-Key": "${SPEC_MISSING}"}`),
			Env:    []string{"SPEC_MISSING="},
			Script: []SpecReply{Text("done")},
			Stdin:  "go\n",
			Check:  skipsServer,
		},
		{
			ID:     "url-is-not-substituted",
			Source: Guard(q545NoSubst),
			Config: `{"servers": [{"id": "test", "url": "{mcp}?key=${SPEC_KEY}"}]}`,
			Env:    []string{specSecretEV},
			Script: []SpecReply{Text("done")},
			Check: func(r Run) error {
				if len(r.MCP) == 0 {
					return fmt.Errorf("the server got no request")
				}
				for _, m := range r.MCP {
					if strings.Contains(m.Query, specSecret) {
						return fmt.Errorf("the URL's query has the variable's value")
					}
				}
				return nil
			},
		},
		{
			ID:     "deny-hides-tool",
			Source: Issue(q545Deny),
			Config: server545(`"deny": ["echo"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Call("echo", echoHi), Text("done")},
			Check: func(r Run) error {
				if err := offered(r, []string{"lookup"}, []string{"echo"}); err != nil {
					return err
				}
				if n := len(r.Sent("echo")); n > 0 {
					return fmt.Errorf("the model called the hidden echo, and it reached the server")
				}
				return nil
			},
		},
		{
			ID:     "deny-matches-whole-names",
			Source: Issue(q545Deny),
			Config: server545(`"deny": ["look", "echo"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Text("done")},
			Check: func(r Run) error {
				return offered(r, []string{"lookup"}, []string{"echo"})
			},
		},
		{
			ID:     "allow-still-restricts",
			Source: Guard("Base has allow, which offers only the tools it lists."),
			Config: server545(`"allow": ["lookup"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Text("done")},
			Check: func(r Run) error {
				return offered(r, []string{"lookup"}, []string{"echo"})
			},
		},
		{
			ID:     "allow-and-deny-refused",
			Source: Issue(q545Both),
			Config: server545(`"allow": ["echo"], "deny": ["lookup"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Text("done")},
			Check:  refusedConfig,
		},
		{
			ID:     "empty-allow-refused",
			Source: Issue(q545Empty),
			Config: server545(`"allow": []`),
			Script: []SpecReply{Text("done")},
			Check:  refusedConfig,
		},
		{
			ID:     "empty-deny-refused",
			Source: Issue(q545Empty),
			Config: server545(`"deny": []`),
			Script: []SpecReply{Text("done")},
			Check:  refusedConfig,
		},
		{
			ID:     "unknown-allow-name-logged",
			Source: Issue(q545Unknown),
			Config: server545(`"allow": ["echo", "lokup"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Text("done")},
			Check:  namesUnknown,
		},
		{
			ID:     "unknown-deny-name-logged",
			Source: Issue(q545Unknown),
			Config: server545(`"deny": ["lokup"]`),
			Tools:  lookupTool,
			Script: []SpecReply{Text("done")},
			Check:  namesUnknown,
		},
	},
	Fuzz: []Fuzz{
		{
			// The server lists some of five tools, and the entry has an allow
			// list, a deny list, both or neither. Some names are parts of
			// others, and some name no tool.
			ID: "filter",
			Gen: func(rng *rand.Rand) input {
				in := input{Script: []SpecReply{Text("done")}}
				for _, n := range filterNames[:5] {
					if rng.IntN(3) > 0 {
						in.Tools = append(in.Tools, SpecTool{Name: n, Result: "ok", ReadOnly: true})
					}
				}
				entry := map[string]any{"id": "test", "url": "{mcp}"}
				pick := func() []string {
					names := []string{}
					for _, i := range rng.Perm(len(filterNames))[:rng.IntN(5)] {
						names = append(names, filterNames[i])
					}
					return names
				}
				switch rng.IntN(8) {
				case 0:
				case 1:
					entry["allow"], entry["deny"] = pick(), pick()
				case 2, 3, 4:
					entry["allow"] = pick()
				default:
					entry["deny"] = pick()
				}
				b, _ := json.Marshal(map[string]any{"servers": []any{entry}})
				in.Config = string(b)
				return in
			},
			Check: func(in input, r Run) error {
				want, unknown, ok := wantFilter(in)
				if !ok {
					return refusedConfig(r)
				}
				if len(r.Requests) == 0 {
					return fmt.Errorf("the model got no request: %s", firstLine(r.Stderr))
				}
				got := slices.Sorted(slices.Values(r.Requests[0].Tools))
				if !slices.Equal(got, want) {
					return fmt.Errorf("the model is offered %v, want %v", got, want)
				}
				for _, n := range unknown {
					if !regexp.MustCompile(`\b` + n + `\b`).MatchString(r.Output()) {
						return fmt.Errorf("no output names the unknown tool %s", n)
					}
				}
				return nil
			},
		},
		{
			// A header mixes plain text with one to three references, to
			// variables that are set, empty or unset.
			ID: "header",
			Gen: func(rng *rand.Rand) input {
				in := input{Stdin: "go\n", Script: []SpecReply{Text("done")}}
				names := []string{"SPEC_A", "SPEC_B", "SPEC_C"}
				for _, n := range names {
					switch rng.IntN(6) {
					case 0:
						in.Env = append(in.Env, n+"=")
					case 1:
					default:
						in.Env = append(in.Env, fmt.Sprintf("%s=val%d", n, rng.IntN(1000)))
					}
				}
				value := "v"
				for range rng.IntN(3) + 1 {
					value += []string{"", " ", "-", "/x="}[rng.IntN(4)] + "${" + names[rng.IntN(3)] + "}"
				}
				in.Config = server545(fmt.Sprintf(`"headers": {"X-Spec-Key": %q}`, value))
				return in
			},
			Check: func(in input, r Run) error {
				want, missing := wantHeader(in)
				if len(missing) == 0 {
					return headerEverywhere(r, "X-Spec-Key", want)
				}
				if len(r.MCP) > 0 {
					return fmt.Errorf("the server got %d requests, and %v is missing", len(r.MCP), missing)
				}
				if !slices.ContainsFunc(missing, func(n string) bool { return strings.Contains(r.Output(), n) }) {
					return fmt.Errorf("no output names any of %v", missing)
				}
				return nil
			},
		},
	},
}
