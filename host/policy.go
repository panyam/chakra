package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// PolicyConfig puts a written policy in front of the main agent's tool calls
// (#737). See WithPolicy.
type PolicyConfig struct {
	// Decider allows a call, asks the user about it, or refuses it. It is
	// required.
	Decider agent.PolicyDecider

	// Principal returns who the session acts for, so the policy can tell who
	// is asking. A server that builds an App per session returns that
	// session's owner. Nil gives the policy no principal.
	Principal func(context.Context) *core.Claims

	// Reach reports what a call to one of the caller's own tools touches,
	// such as whose order it opens. Extensions report theirs through
	// ReachReporter.
	Reach agent.ReachFunc

	// ActingAs returns who a call to a source's tools is made by, for the
	// audit record (AuditRecord.ActingAs). sourceID is the server's or tool
	// source's id. Say WithServerTokens gives the helpdesk server a token that
	// the agent exchanged for maya's. ActingAs then returns the agent's client
	// id, the same as the token's act claim, and Principal says maya. For
	// maya's own token it returns "maya". Nil leaves the field empty.
	ActingAs func(ctx context.Context, sourceID string) string

	// Recorder receives one record per call. Nil records nothing. With a
	// RunStore the host stores each decision too, and AuditRecords reads them
	// back.
	Recorder agent.DecisionRecorder
}

// WithPolicy runs every tool call of the main agent past a policy. The policy
// sees the call, who the session acts for, what the session did so far, and
// what the call reaches outside the session.
//
// An "ask" puts one question to the user, through the same queue as an
// approval. The user approves the call, or the same thing for the rest of the
// session. These approvals and the session's facts follow the run. A new or
// resumed run has no approvals, and a resumed one gets its facts back from
// its history.
//
// The policy runs right before the permission gate, and that gate still
// decides about a call the policy allows. A session with no
// Config.Approval gets a permission gate that asks only when the policy does.
// Sub-agents don't run the policy. A team replaces the main agent, so NewApp
// refuses the two together.
func WithPolicy(cfg PolicyConfig) AppOption {
	return func(o *appOptions) { o.policy = &cfg }
}

// ReachReporter is an optional interface an Extension implements to report
// what a call to one of its tools touches, and whether the session was given
// it. A policy reads the report (WithPolicy). Reach returns nil for a tool
// the extension doesn't own. It gets the arguments as they will execute, and
// it must not change anything.
type ReachReporter interface {
	Reach(ctx context.Context, info agent.ToolCallInfo) []agent.Reach
}

// The answers ApprovalConfig.Outside takes.
const (
	OutsideAllow  = "allow"
	OutsideAsk    = "ask"
	OutsideRefuse = "refuse"
)

// OutsideDecider answers every call that reaches outside the session, or that
// may do so, with one of OutsideAllow, OutsideAsk and OutsideRefuse. It allows
// every other call. ApprovalConfig.Outside uses it.
//
// A call that only reads files in the readable folders counts as inside. See
// ApprovalConfig.Readable.
func OutsideDecider(answer string, readable ...string) (agent.PolicyDecider, error) {
	dirs := make([]string, len(readable))
	for i, dir := range readable {
		dirs[i] = filepath.Clean(agent.ExpandHome(dir))
		if !filepath.IsAbs(dirs[i]) || dirs[i] == "/" {
			return nil, fmt.Errorf("host: approval.readable has %q, want a folder that is absolute or starts with ~/", dir)
		}
	}
	dec := agent.PolicyDecision{Policy: "outside-" + answer}
	switch answer {
	case OutsideAllow:
		dec.Allow = true
	case OutsideAsk:
		dec.Ask = true
	case OutsideRefuse:
	default:
		return nil, fmt.Errorf("host: approval.outside is %q, want %s, %s or %s", answer, OutsideAllow, OutsideAsk, OutsideRefuse)
	}
	return agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
		out := slices.DeleteFunc(req.NotGiven(), func(r agent.Reach) bool { return readableReach(dirs, r) })
		if len(out) == 0 {
			return agent.PolicyDecision{Allow: true}, nil
		}
		d := dec
		d.Reason = reachText(out, "; ")
		return d, nil
	}), nil
}

// readableReach reports whether r only reads something in dirs. r.ID has its
// links resolved, so a link that leads out of dirs doesn't count.
func readableReach(dirs []string, r agent.Reach) bool {
	return len(dirs) > 0 && r.ReadOnly && r.Kind == agent.ReachPath && agent.PathReach(dirs, r.ID, r.Action).Where == agent.ReachInside
}

// policyConfig is the session's policy: WithPolicy's, or the one
// approval.outside asks for. It is nil with neither.
func policyConfig(cfg *Config, given *PolicyConfig) (*PolicyConfig, error) {
	outside := ""
	var readable []string
	if cfg.Approval != nil {
		outside, readable = cfg.Approval.Outside, cfg.Approval.Readable
	}
	switch {
	case outside == "" && len(readable) > 0:
		return nil, errors.New("host: approval.readable needs approval.outside")
	case given != nil && outside != "":
		return nil, errors.New("host: set WithPolicy or approval.outside, not both")
	case outside != "":
		dec, err := OutsideDecider(outside, readable...)
		if err != nil {
			return nil, err
		}
		given = &PolicyConfig{Decider: dec}
	case given == nil:
		return nil, nil
	}
	if cfg.Team != nil {
		return nil, errors.New("host: a team can't run under a policy, since its members have no permission gate")
	}
	return given, nil
}

// buildPolicyGate makes the gate that runs p and then approval.
func (a *App) buildPolicyGate(p *PolicyConfig, approval *agent.TieredApproval, labels map[string]agent.Provenance) (*agent.PolicyGate, error) {
	return agent.NewPolicyGate(agent.PolicyGateConfig{
		Decider:   p.Decider,
		Principal: p.Principal,
		Classify:  a.classifyTool(labels),
		Reach:     agent.CombineReach(p.Reach, a.extensionReach),
		Approval:  approval,
		Recorder:  agent.Recorders{p.Recorder, a.audit},
	})
}

func (a *App) extensionReach(ctx context.Context, info agent.ToolCallInfo) []agent.Reach {
	var out []agent.Reach
	for _, ext := range a.extensions {
		if r, ok := ext.(ReachReporter); ok {
			out = append(out, r.Reach(ctx, info)...)
		}
	}
	return out
}

// policyAskSchema is a plain approval with one more box. The box starts empty,
// so an approval covers one call unless the user says otherwise.
var policyAskSchema = json.RawMessage(`{"type":"object","properties":{` +
	`"confirm":{"type":"boolean","title":"Allow this call"},` +
	`"session":{"type":"boolean","title":"Also allow it for the rest of this session","default":false}},` +
	`"required":["confirm"]}`)

// askPolicy puts a policy's question to the user through present.
func (a *App) askPolicy(present agent.ElicitationUI) agent.PolicyAskFunc {
	return func(ctx context.Context, info agent.ToolCallInfo) (agent.AskAnswer, error) {
		ctx = withAskedCall(ctx, info)
		res, err := present(ctx, core.ElicitationRequest{Message: a.renderPolicyAsk(ctx, info), RequestedSchema: policyAskSchema})
		if err != nil {
			return agent.AskDeclined, err
		}
		if yes, _ := res.Content["confirm"].(bool); res.Action != "accept" || !yes {
			return agent.AskDeclined, nil
		}
		a.noteApprovedSkillLoad(info)
		if session, _ := res.Content["session"].(bool); session {
			return agent.AskSession, nil
		}
		return agent.AskOnce, nil
	}
}

// renderPolicyAsk is the call as an approval shows it, then what it reaches
// outside the session. The host writes the second part itself, so the user
// reads it whatever the policy's own reason says.
func (a *App) renderPolicyAsk(ctx context.Context, info agent.ToolCallInfo) string {
	text := a.renderApproval(ctx, info)
	ask := info.PolicyAsk
	if len(ask.Reaches) > 0 {
		text += "\n\n" + reachText(ask.Reaches, "\n")
	}
	if ask.Reason != "" && ask.Reason != reachText(ask.Reaches, "; ") {
		text += "\n\n" + ask.Reason
	}
	return text
}

// reachText lists what a call reaches, each thing once.
func reachText(reaches []agent.Reach, sep string) string {
	var lines []string
	for _, r := range reaches {
		if line := r.String(); !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, sep)
}
