package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
)

// #661: ToolSource on sub-agent and team tool events, and a config block
// for the stuck detector.

const (
	q661Children = "A sub-agent's tool events reach surfaces as `HostSubAgentEvent`, and a team member's do too. Neither has the field."
	q660Main     = "#660 puts `HostEvent.ToolSource` on the main agent's tool events."
	q661StuckOn  = "An agentchat user has no way to turn the detector on from config."
	q661Block    = "A `stuck` block with the thresholds and a collapse switch would serve that user."

	helperConfig = `{"subAgents": [{"name": "helper", "description": "helps"}]}`
	echoHi       = `{"message":"hi"}`
	echoSame     = `{"message":"same"}`
)

// wantSource is the reference model for which source serves a call, as
// #661 and #660 describe it. The stub MCP server is "test", and it serves
// echo to every agent. The main agent's call to a sub-agent or fan-out
// group gets the source base gives it. The issue makes no claim about any
// other call, such as a transfer or an unknown tool, so ok is false.
func wantSource(config, agent, tool string) (want string, ok bool) {
	var c struct {
		SubAgents []struct{ Name string } `json:"subAgents"`
		FanOut    []struct{ Name string } `json:"fanOut"`
	}
	json.Unmarshal([]byte(config), &c)
	switch {
	case tool == "echo":
		return "test", true
	case agent == "main" && slices.ContainsFunc(c.SubAgents, func(s struct{ Name string }) bool { return s.Name == tool }):
		return "subagent:" + tool, true
	case agent == "main" && slices.ContainsFunc(c.FanOut, func(s struct{ Name string }) bool { return s.Name == tool }):
		return "fanout:" + tool, true
	}
	return "", false
}

// sourcesMatch checks every tool event in r against wantSource, and that
// every scripted call produced a begin event.
func sourcesMatch(config string, script []SpecReply, r Run) error {
	calls, begins := 0, 0
	for _, rep := range script {
		calls += len(rep.Calls)
	}
	for _, e := range r.ToolEvents() {
		if e.Kind == "tool-begin" {
			begins++
		}
		if want, ok := wantSource(config, e.Agent, e.Tool); ok && e.Source != want {
			return fmt.Errorf("%s %s %s: ToolSource %q, want %q", e.Agent, e.Kind, e.Tool, e.Source, want)
		}
	}
	if begins != calls {
		return fmt.Errorf("%d tool-begin events for %d scripted calls", begins, calls)
	}
	return nil
}

// wantStuckEnds is the reference model for the repeat check: the steps at
// which the last repeats steps were identical. A run of five identical steps
// with repeats 3 ends a finding at steps 3, 4 and 5.
func wantStuckEnds(steps []string, repeats int) []int {
	var ends []int
	for i := repeats; i <= len(steps); i++ {
		run := steps[i-repeats : i]
		if !slices.ContainsFunc(run, func(s string) bool { return s != run[0] }) {
			ends = append(ends, i)
		}
	}
	return ends
}

func stuckEnds(r Run) []int {
	var ends []int
	for _, s := range r.Stuck() {
		if len(s.Steps) > 0 {
			ends = append(ends, s.Steps[len(s.Steps)-1])
		}
	}
	return ends
}

func repeatEcho(n int, args string) []SpecReply {
	var s []SpecReply
	for range n {
		s = append(s, Call("echo", args))
	}
	return append(s, Text("done"))
}

var spec661 = Spec{
	Issue:   661,
	Changes: []string{"sub-agent-event payload.ToolSource"},
	Cases: []Case{
		{
			ID:     "subagent-tool-source",
			Source: Issue(q661Children),
			Config: helperConfig,
			Script: []SpecReply{Call("helper", `{"task":"look"}`), Call("echo", echoHi), Text("child done"), Text("done")},
			Check: func(r Run) error {
				return allSource(r.Tool("helper", "echo"), "helper's echo", "test")
			},
		},
		{
			ID:     "fanout-member-tool-source",
			Source: Issue(q661Children),
			Config: `{"fanOut": [{"name": "ask_all", "description": "ask everyone", "members": [{"name": "rev1", "description": "one"}]}]}`,
			Script: []SpecReply{Call("ask_all", `{"task":"look"}`), Call("echo", echoHi), Text("member done"), Text("done")},
			Check: func(r Run) error {
				return allSource(r.Tool("rev1", "echo"), "fan-out member rev1's echo", "test")
			},
		},
		{
			ID:     "team-member-tool-source",
			Source: Issue(q661Children),
			Config: `{"team": {"start": "triage", "members": [{"name": "triage", "handoffTo": ["specialist"]}, {"name": "specialist"}]}}`,
			Script: []SpecReply{Call("echo", echoHi), Call("transfer_to_specialist", `{}`), Text("specialist answers")},
			Check: func(r Run) error {
				return allSource(r.Tool("triage", "echo"), "team member triage's echo", "test")
			},
		},
		{
			ID:     "main-echo-tool-source",
			Source: Guard(q660Main),
			Script: []SpecReply{Call("echo", echoHi), Text("done")},
			Check: func(r Run) error {
				return allSource(r.Tool("main", "echo"), "main echo", "test")
			},
		},
		{
			ID:     "main-subagent-call-tool-source",
			Source: Guard(q660Main),
			Config: helperConfig,
			Script: []SpecReply{Call("helper", `{"task":"look"}`), Call("echo", echoHi), Text("child done"), Text("done")},
			Check: func(r Run) error {
				return allSource(r.Tool("main", "helper"), "main helper", "subagent:helper")
			},
		},
		{
			ID:     "main-subagent-source-ids-repeat",
			Source: Guard("A model connection may number calls per request, so a child can reuse its parent's call id. Base keeps the main agent's source then."),
			Config: helperConfig,
			Script: []SpecReply{CallID("c1", "helper", `{"task":"look"}`), CallID("c1", "echo", echoHi), Text("child done"), Text("done")},
			Check: func(r Run) error {
				return allSource(r.Tool("main", "helper"), "main helper", "subagent:helper")
			},
		},
		{
			ID:     "stuck-off-without-block",
			Source: Guard("Base has no detector in agentchat, so a config without the block must not gain one."),
			Script: repeatEcho(4, echoSame),
			Check: func(r Run) error {
				if n := len(r.Stuck()); n > 0 {
					return fmt.Errorf("%d stuck events without a stuck block, want none", n)
				}
				return nil
			},
		},
		{
			ID:     "stuck-block-turns-detector-on",
			Source: Issue(q661StuckOn),
			Config: `{"stuck": {}}`,
			Script: repeatEcho(4, echoSame),
			Check: func(r Run) error {
				if len(r.Stuck()) == 0 {
					return fmt.Errorf("four identical steps with an empty stuck block: no stuck event")
				}
				return nil
			},
		},
		{
			ID:      "stuck-repeats-threshold",
			Source:  Issue(q661Block),
			Assumes: `the stuck block's threshold keys are agent.StuckConfig's fields in lower camel case, such as "repeats"`,
			Config:  `{"stuck": {"repeats": 5}}`,
			Script:  repeatEcho(5, echoSame),
			Check: func(r Run) error {
				if got := stuckEnds(r); !slices.Equal(got, []int{5}) {
					return fmt.Errorf("with repeats 5, five identical steps: findings end at steps %v, want [5]", got)
				}
				return nil
			},
		},
		{
			ID:      "stuck-collapse-switch",
			Source:  Issue(q661Block),
			Assumes: `the stuck block's collapse switch is "policy": "collapse" or "collapse": true`,
			// PR #669 wrote the first, and every agent run wrote the second.
			Config: `{"stuck": {"policy": "collapse"}}`,
			Alt:    []string{`{"stuck": {"collapse": true}}`},
			Script: repeatEcho(5, echoSame),
			Check: func(r Run) error {
				// The detector trips after step 3, so requests 4 to 6 come after.
				if len(r.Requests) < 6 {
					return fmt.Errorf("%d model requests, want 6", len(r.Requests))
				}
				for _, req := range r.Requests[3:] {
					if req.ToolMessages != 1 {
						return fmt.Errorf("request %d after the detector tripped carries %d tool results, want 1 copy of the repeated step", req.N, req.ToolMessages)
					}
				}
				return nil
			},
		},
	},
	Fuzz: []Fuzz{
		{
			// The main agent calls echo or delegates to a sub-agent or a
			// fan-out member, which calls echo a few times. Call ids come
			// from c1 to c3, so a child often reuses its parent's id.
			ID: "tool-source",
			Gen: func(rng *rand.Rand) input {
				config := `{"subAgents": [{"name": "helper", "description": "helps"}],
				  "fanOut": [{"name": "ask_all", "description": "ask everyone", "members": [{"name": "rev1", "description": "one"}]}]}`
				id := func() string { return fmt.Sprintf("c%d", rng.IntN(3)+1) }
				var s []SpecReply
				for range rng.IntN(4) + 1 {
					switch rng.IntN(3) {
					case 0:
						s = append(s, CallID(id(), "echo", echoHi))
						continue
					case 1:
						s = append(s, CallID(id(), "helper", `{"task":"t"}`))
					case 2:
						s = append(s, CallID(id(), "ask_all", `{"task":"t"}`))
					}
					for range rng.IntN(3) {
						s = append(s, CallID(id(), "echo", `{"message":"child"}`))
					}
					s = append(s, Text("child done"))
				}
				return input{Config: config, Script: append(s, Text("done"))}
			},
			Check: func(in input, r Run) error { return sourcesMatch(in.Config, in.Script, r) },
		},
		{
			// The main agent calls echo with "a" or "b", one to seven times,
			// under a stuck block with a random repeats threshold.
			ID:      "stuck-repeats",
			Assumes: `the stuck block's "alternations": -1 turns that check off, as it does in agent.StuckConfig`,
			Gen: func(rng *rand.Rand) input {
				repeats := rng.IntN(3) + 2
				config := fmt.Sprintf(`{"stuck": {"repeats": %d, "alternations": -1}}`, repeats)
				var s []SpecReply
				for range rng.IntN(7) + 1 {
					s = append(s, Call("echo", fmt.Sprintf(`{"message":%q}`, []string{"a", "b"}[rng.IntN(2)])))
				}
				return input{Config: config, Script: append(s, Text("done"))}
			},
			Check: func(in input, r Run) error {
				var c struct {
					Stuck struct{ Repeats int } `json:"stuck"`
				}
				json.Unmarshal([]byte(in.Config), &c)
				var steps []string
				for _, rep := range in.Script {
					if len(rep.Calls) > 0 {
						steps = append(steps, rep.Calls[0].Args)
					}
				}
				want := wantStuckEnds(steps, c.Stuck.Repeats)
				if got := stuckEnds(r); !slices.Equal(got, want) {
					return fmt.Errorf("repeats %d: findings end at steps %v, want %v", c.Stuck.Repeats, got, want)
				}
				return nil
			},
		},
	},
}

// specs maps an issue to its spec.
var specs = map[int]*Spec{498: &spec498, 506: &spec506, 531: &spec531, 544: &spec544, 545: &spec545, 546: &spec546, 560: &spec560, 561: &spec561, 652: &spec652, 661: &spec661}
