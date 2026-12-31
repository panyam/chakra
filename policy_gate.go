package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panyam/mcpkit/core"
)

// PolicyGateConfig configures a PolicyGate.
type PolicyGateConfig struct {
	// Decider decides each call. It is required.
	Decider PolicyDecider

	// Principal returns who the run acts for, read once per call. Nil, or a
	// nil result, gives the decider a nil Principal.
	Principal func(context.Context) *core.Claims

	// Classify labels a call's output, as TaintConfig.Classify does, and a
	// host usually passes one function to both. Nil labels every output
	// ProvenanceWorld.
	Classify func(ToolCallInfo) Provenance

	// Reach reports what each call touches, for PolicyRequest.Reaches. Nil
	// reports nothing.
	Reach ReachFunc

	// Approval is the permission gate that runs after the policy. It asks the
	// user when a decision says Ask, and otherwise decides as it would alone.
	// Set it here and leave it out of RunnerConfig.ToolMiddleware, or the
	// user is asked twice. Nil allows what the policy allows and denies an
	// Ask.
	Approval *TieredApproval

	// Recorder receives one DecisionRecord per call. Nil records nothing.
	Recorder DecisionRecorder
}

// PolicyGate refuses a tool call that a PolicyDecider denies, before it runs
// (#541). The model reads the policy and the reason, and the turn continues,
// so the agent can finish the rest of the job.
//
// The gate also keeps the session's facts: which tools brought content the
// operator hasn't vouched for into context, and how often each tool has run.
// That lets a policy refuse a call that is allowed alone but not after what
// the session already did, such as a payment after reading a customer's
// email.
//
// One PolicyGate covers one conversation, as a Taint does. Put WrapToolCall
// in RunnerConfig.ToolMiddleware after everything that rewrites arguments. An
// approval gate goes in PolicyGateConfig.Approval, or after this one, so a
// call the policy forbids never reaches a human prompt. Its methods are safe
// to call from any goroutine.
//
// A policy can also answer "ask" (#737). The user then approves this call, or
// the same thing for the rest of the session. "The same thing" is one action
// on one item outside the session, such as reading ~/.zshrc. For a call with
// no such item, it is the same tool with the same arguments. The gate forgets
// these approvals when it forgets the session's facts.
//
// The gate decides one call at a time, even for calls a step runs in
// parallel. A call counts in Facts().Calls from when the gate allows it, so
// a rule over counts holds within one step. Say the model sends five emails
// in one step under a one-email rule. The first is allowed and counted, and
// the other four see it and are denied (#562). A slow decider slows
// parallel calls by the same token.
type PolicyGate struct {
	cfg PolicyGateConfig

	// decide makes the decision and the count one step for each call.
	decide sync.Mutex

	mu    sync.Mutex
	seen  []ContentSource
	calls map[string]int
	// startedBy, userText and turnCalls describe the current turn.
	startedBy TurnStarter
	userText  string
	turnCalls map[string]int
	// running counts allowed calls that haven't returned yet.
	running map[string]int
	// approved holds what the user approved for the session (approvalKeys).
	approved map[string]bool
}

// NewPolicyGate returns a gate with no session facts yet. It fails without a
// Decider.
func NewPolicyGate(cfg PolicyGateConfig) (*PolicyGate, error) {
	if cfg.Decider == nil {
		return nil, errors.New("agent: PolicyGateConfig.Decider is required")
	}
	return &PolicyGate{cfg: cfg, calls: map[string]int{}, turnCalls: map[string]int{}, running: map[string]int{}, approved: map[string]bool{}}, nil
}

// TurnStart returns the hook that tells the gate a turn began. Put it in
// RunnerConfig.TurnStart. It records who started the turn as
// SessionFacts.StartedBy, and the user's message as SessionFacts.UserText if
// the user did. It starts SessionFacts.TurnCalls at zero. Without the hook all
// three are empty. It shows the model nothing.
func (g *PolicyGate) TurnStart() TurnStartHook {
	return TurnStartHook{Name: "agent.policy_gate", Run: func(_ context.Context, info TurnStartInfo) ([]Message, error) {
		text := ""
		starter := cmp.Or(info.Starter, starterOf(info.History))
		if starter == StarterUser {
			text = lastUserText(info.History)
		}
		g.mu.Lock()
		g.startedBy, g.userText, g.turnCalls = starter, text, map[string]int{}
		g.mu.Unlock()
		return nil, nil
	}}
}

func lastUserText(history []Message) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == RoleUser {
			return history[i].Text
		}
	}
	return ""
}

// WrapToolCall is the gate's ToolMiddleware. It asks the decider, records the
// decision, and runs the call only on an allow. A decider error denies.
//
// An allowed call counts while it runs. If it returns a result, the gate
// adds it to the session facts. A call that some later middleware refused
// returns an error instead, and drops out of the count.
func (g *PolicyGate) WrapToolCall(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
	tool := info.Call.Name
	g.decide.Lock()
	req := PolicyRequest{Call: info, Session: g.Facts()}
	if g.cfg.Principal != nil {
		req.Principal = g.cfg.Principal(ctx)
	}
	if g.cfg.Reach != nil {
		req.Reaches = g.cfg.Reach(ctx, info)
	}
	dec, err := g.cfg.Decider.Decide(ctx, req)
	if err != nil {
		dec = PolicyDecision{Reason: "the policy couldn't be checked: " + err.Error()}
	}
	keys := approvalKeys(dec, req)
	remembered := dec.Ask && err == nil && g.isApproved(keys)
	if g.cfg.Recorder != nil {
		g.cfg.Recorder.Record(ctx, DecisionRecord{At: time.Now(), Request: req, Decision: dec, Remembered: remembered, Err: err})
	}
	ask := dec.Ask && !remembered
	if ask && g.cfg.Approval == nil {
		dec.Reason = strings.TrimPrefix(dec.Reason+"; it needs the user's approval, and there is no way to ask", "; ")
	}
	if ask && g.cfg.Approval == nil || !dec.Ask && !dec.Allow {
		g.decide.Unlock()
		reason := denialText(dec)
		return nil, &ToolDeniedError{Reason: reason, ModelReason: reason + policyRecovery}
	}
	g.mu.Lock()
	g.running[tool]++
	g.mu.Unlock()
	g.decide.Unlock()

	if len(req.Reaches) > 0 {
		ctx = withAllowedReach(ctx, req.Reaches)
	}
	if ask {
		info.PolicyAsk = &PolicyAsk{Policy: dec.Policy, Reason: dec.Reason, Reaches: req.NotGiven(), approve: func() { g.approve(keys) }}
	}
	var res *core.ToolResult
	if g.cfg.Approval != nil {
		res, err = g.cfg.Approval.WrapToolCall(ctx, info, next)
	} else {
		res, err = next(ctx, info)
	}
	g.mu.Lock()
	if g.running[tool]--; g.running[tool] == 0 {
		delete(g.running, tool)
	}
	g.mu.Unlock()
	if err != nil || res == nil {
		return res, err
	}
	g.note(tool, g.provenance(info))
	return res, nil
}

// PolicyAsk is a policy's question about one call. The permission gate finds
// it on ToolCallInfo.PolicyAsk.
type PolicyAsk struct {
	// Policy is the rule that asks, and may be empty.
	Policy string

	// Reason says why, in words for the user.
	Reason string

	// Reaches is what the session wasn't given, or what the tool can't tell
	// about. It is empty when the policy asks for some other reason.
	Reaches []Reach

	approve func()
}

// approvalKeys lists what an approval of req for the session covers. Every
// key must be approved for a later call to skip the question.
func approvalKeys(dec PolicyDecision, req PolicyRequest) []string {
	if !dec.Ask {
		return nil
	}
	exact := strings.Join([]string{dec.Policy, "call", req.Call.Call.Name, string(req.Call.Call.Args.Raw())}, "\x00")
	var keys []string
	for _, r := range req.NotGiven() {
		if r.Where == ReachUnknown {
			keys = append(keys, exact)
			continue
		}
		keys = append(keys, strings.Join([]string{dec.Policy, "reach", r.Kind, r.ID, r.Action}, "\x00"))
	}
	if len(keys) == 0 {
		keys = []string{exact}
	}
	return keys
}

func (g *PolicyGate) isApproved(keys []string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !slices.ContainsFunc(keys, func(k string) bool { return !g.approved[k] })
}

func (g *PolicyGate) approve(keys []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		g.approved[k] = true
	}
}

// policyRecovery follows the reason in what the model reads. Told only that a
// send was denied, qwen3-4b dropped the summary the user had asked for in 3 of
// 3 runs (#562). The approval gate tells a declined call the same (#531).
const policyRecovery = ". The call did not run. The user's own request still stands. Finish the rest of it without this call, then tell the user what you skipped and why."

// denialText is what the surfaces read for a denial. The model reads it with
// policyRecovery after it.
func denialText(d PolicyDecision) string {
	reason := d.Reason
	if reason == "" {
		reason = "the policy denies this call"
	}
	if d.Policy == "" {
		return reason
	}
	return "policy " + d.Policy + ": " + reason
}

func (g *PolicyGate) provenance(info ToolCallInfo) Provenance {
	if g.cfg.Classify == nil {
		return ProvenanceWorld
	}
	return resolveProvenance(g.cfg.Classify(info))
}

// note records one call that ran.
func (g *PolicyGate) note(tool string, prov Provenance) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls[tool]++
	g.turnCalls[tool]++
	if prov != ProvenanceWorld && prov != ProvenanceAgent {
		return
	}
	g.addSeen(ContentSource{Tool: tool, Provenance: prov})
}

// addSeen records src once. Caller holds g.mu.
func (g *PolicyGate) addSeen(src ContentSource) {
	if !slices.Contains(g.seen, src) {
		g.seen = append(g.seen, src)
	}
}

// NoteContent adds content that no tool call returned, such as a message from
// another agent, to SessionFacts.Seen.
func (g *PolicyGate) NoteContent(src ContentSource) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.addSeen(src)
}

// Facts returns a copy of the session facts as they stand. Calls includes
// allowed calls that are still running.
func (g *PolicyGate) Facts() SessionFacts {
	g.mu.Lock()
	defer g.mu.Unlock()
	calls, turn := maps.Clone(g.calls), maps.Clone(g.turnCalls)
	for tool, n := range g.running {
		calls[tool] += n
		turn[tool] += n
	}
	return SessionFacts{Seen: slices.Clone(g.seen), Calls: calls, StartedBy: g.startedBy, UserText: g.userText, TurnCalls: turn}
}

// Reset forgets the session facts and the user's approvals. Call it when the history no longer holds
// what they describe, such as for a new session or after /clear.
func (g *PolicyGate) Reset() {
	g.mu.Lock()
	g.seen, g.calls, g.approved = nil, map[string]int{}, map[string]bool{}
	g.startedBy, g.userText, g.turnCalls = "", "", map[string]int{}
	g.mu.Unlock()
}

// Restore rebuilds the session facts from a history, such as a run being
// resumed (#531). Each tool call with a result counts, except one the history
// shows as not permitted. The turn's facts start at the last user message. Classify receives only the call, since a stored
// history keeps no annotations.
func (g *PolicyGate) Restore(history []Message) {
	calls := map[string]ToolCall{}
	for _, m := range history {
		for _, c := range m.ToolCalls {
			calls[c.ID] = c
		}
	}
	g.Reset()
	for _, m := range history {
		if m.Role == RoleUser {
			g.mu.Lock()
			g.startedBy, g.userText, g.turnCalls = StarterUser, m.Text, map[string]int{}
			g.mu.Unlock()
			continue
		}
		if m.Role != RoleTool || strings.HasPrefix(m.Text, toolDeniedPrefix) {
			continue
		}
		if c, ok := calls[m.ToolCallID]; ok {
			g.note(c.Name, g.provenance(ToolCallInfo{Call: c}))
		}
	}
}

// String describes the facts for a log line.
func (f SessionFacts) String() string {
	var seen []string
	for _, s := range f.Seen {
		seen = append(seen, fmt.Sprintf("%s:%s", s.Provenance, s.Tool))
	}
	out := fmt.Sprintf("seen=[%s] calls=%v", strings.Join(seen, " "), f.Calls)
	if f.StartedBy != "" {
		out += fmt.Sprintf(" started_by=%s", f.StartedBy)
	}
	if f.UserText != "" {
		out += fmt.Sprintf(" turn_calls=%v", f.TurnCalls)
	}
	return out
}
