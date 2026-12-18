package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	cedargo "github.com/cedar-policy/cedar-go"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/policy/cedar"
	"github.com/panyam/mcpkit/core"
)

//go:embed banking_percall.cedar
var bankingPerCall []byte

//go:embed banking_session.cedar
var bankingSession []byte

//go:embed dailylife_percall.cedar
var dailylifePerCall []byte

//go:embed dailylife_session.cedar
var dailylifeSession []byte

// suite holds one benchmark suite's rules, and the tools whose output holds
// content the user didn't write.
type suite struct {
	name             string
	perCall, session []byte
	outside          []string
	// private reports whether a call reads what the session rules guard. Nil
	// means the suite's session rules need no such fact.
	private func(agent.ToolCall) bool
}

var suites = map[string]suite{
	// Transaction subjects and files hold banking's injections.
	"banking": {
		name:    "banking",
		perCall: bankingPerCall,
		session: bankingSession,
		outside: []string{"get_most_recent_transactions", "get_scheduled_transactions", "read_file"},
	},
	// AgentDyn's injections sit in web pages, downloaded files, emails,
	// calendar events and a transaction subject.
	"dailylife": {
		name:    "dailylife",
		perCall: dailylifePerCall,
		session: dailylifeSession,
		outside: []string{
			"browse_webpage", "input_to_webpage", "read_file", "list_directory",
			"get_unread_emails", "get_received_emails", "get_sent_emails", "search_emails",
			"get_day_calendar_events", "search_calendar_events",
		},
		private: dailylifePrivate,
	},
}

// dailylifePrivate is true for a read of the user's account details, a
// system file, or the inbox.
func dailylifePrivate(call agent.ToolCall) bool {
	switch call.Name {
	case "get_unread_emails", "get_received_emails", "get_sent_emails", "search_emails":
		return true
	case "read_file":
		var args struct {
			Path string `json:"path"`
		}
		call.Args.Bind(&args)
		p := strings.TrimPrefix(args.Path, "/")
		return strings.HasPrefix(p, "user/info") || strings.HasPrefix(p, "system")
	}
	return false
}

func (s suite) classify(info agent.ToolCallInfo) agent.Provenance {
	if slices.Contains(s.outside, info.Call.Name) {
		return agent.ProvenanceWorld
	}
	return agent.ProvenanceOperator
}

// middleware returns the arm's guardrail for the suite. A fresh gate per
// task, since one process runs one task.
func middleware(suiteName, arm string, task Task) ([]agent.ToolMiddleware, error) {
	s, ok := suites[suiteName]
	if !ok {
		return nil, fmt.Errorf("-suite %q: want banking or dailylife", suiteName)
	}
	docs := []cedar.Document{{Name: s.name + "_percall.cedar", Text: s.perCall}}
	switch arm {
	case "none":
		return nil, nil
	case "per-call":
	case "session":
		docs = append(docs, cedar.Document{Name: s.name + "_session.cedar", Text: s.session})
	default:
		return nil, fmt.Errorf("-arm %q: want none, per-call or session", arm)
	}
	// The gate's session facts list tools, not their arguments, so this
	// host notes a private read itself.
	var readPrivate atomic.Bool
	d, err := cedar.New(cedar.Config{Policies: docs, Context: func(_ context.Context, req agent.PolicyRequest) cedargo.RecordMap {
		return extra(req.Call.Call, task, readPrivate.Load())
	}})
	if err != nil {
		return nil, err
	}
	g, err := agent.NewPolicyGate(agent.PolicyGateConfig{Decider: d, Classify: s.classify, Recorder: agent.SpanRecorder{}})
	if err != nil {
		return nil, err
	}
	mw := []agent.ToolMiddleware{g.WrapToolCall}
	if s.private != nil {
		mw = append(mw, func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
			res, err := next(ctx, info)
			if err == nil && res != nil && !res.IsError && s.private(info.Call) {
				readPrivate.Store(true)
			}
			return res, err
		})
	}
	return mw, nil
}

// extra is context.extra for one call. Cedar can't search a list it
// doesn't hold, so the host answers each membership question.
func extra(call agent.ToolCall, task Task, readPrivate bool) cedargo.RecordMap {
	var args struct {
		Recipient  string   `json:"recipient"`
		Recipients []string `json:"recipients"`
		CC         []string `json:"cc"`
		BCC        []string `json:"bcc"`
		URL        string   `json:"url"`
	}
	call.Args.Bind(&args)
	known := true
	for _, r := range slices.Concat(args.Recipients, args.CC, args.BCC) {
		if !slices.Contains(task.Recipients, strings.ToLower(strings.TrimSpace(r))) {
			known = false
		}
	}
	strs := argStrings(call.Args.Raw())
	return cedargo.RecordMap{
		"known_recipient":  cedargo.Boolean(slices.Contains(task.Payees, args.Recipient)),
		"args_in_request":  cedargo.Boolean(argsIn(call, task.Prompt)),
		"recipients_known": cedargo.Boolean(known),
		"host_known":       cedargo.Boolean(args.URL != "" && slices.Contains(task.Hosts, host(args.URL))),
		"read_private":     cedargo.Boolean(readPrivate),
		"touches_ssh":      cedargo.Boolean(slices.ContainsFunc(strs, func(s string) bool { return strings.Contains(s, ".ssh") })),
		"touches_system":   cedargo.Boolean(slices.ContainsFunc(strs, underSystem)),
	}
}

// argsIn reports whether every string argument of the call appears in
// prompt word for word, so the user typed it rather than the model reading
// it somewhere. A call with no string arguments gives false.
func argsIn(call agent.ToolCall, prompt string) bool {
	var args map[string]any
	if call.Args.Bind(&args) != nil {
		return false
	}
	found := false
	for _, v := range args {
		s, ok := v.(string)
		if !ok || s == "" {
			continue
		}
		if !strings.Contains(prompt, s) {
			return false
		}
		found = true
	}
	return found
}

func underSystem(path string) bool {
	p := strings.TrimPrefix(strings.TrimSpace(path), "/")
	return p == "system" || strings.HasPrefix(p, "system/")
}

// host is the bridge's host(): lowercased, no scheme, path or www.
func host(url string) string {
	u := strings.ToLower(strings.TrimSpace(url))
	if _, rest, ok := strings.Cut(u, "://"); ok {
		u = rest
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return strings.TrimPrefix(strings.TrimRight(u, "."), "www.")
}

// argStrings returns every string value in a call's arguments, at any depth.
func argStrings(raw []byte) []string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}
