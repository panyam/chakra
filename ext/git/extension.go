package git

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// Extension contributes the git tools, and reports what each turn changed in
// the workspace (#151). It snapshots the work tree when a turn starts and
// again when it ends. It announces a one-line summary to every surface, and
// keeps the diff for /diff and for LastTurn.
//
// It reports on version control and restores nothing. ext/checkpoint puts
// files back, and the two don't share snapshots.
type Extension struct {
	host.BaseExtension
	src *Source

	mu       sync.Mutex
	before   map[string]string // TurnStart's snapshots, without the ones that failed
	ended    bool              // a turn has ended, so last is about one
	last     TurnDiff
	announce func(string)
}

// New builds the extension over Config.Roots. At least one must be inside a git
// work tree, or New returns ErrNoRepository, unless Config.AllowNone is set.
func New(cfg Config) (*Extension, error) {
	src, err := NewSource(cfg)
	if err != nil {
		return nil, err
	}
	return &Extension{src: src}, nil
}

// Name returns "git". The tools register under this source id.
func (e *Extension) Name() string { return "git" }

// Tools returns the git tools Config enabled.
func (e *Extension) Tools() (agent.ToolSource, error) { return e.src, nil }

// Source is the tool set, for a caller that wants Diff without going through
// a tool call, such as a review (#152).
func (e *Extension) Source() *Source { return e.src }

// UseSubAgents implements host.SubAgentUser. The review sub-agent runs on the
// session's provider with its read-only tools, and renders like the host's
// own sub-agents.
func (e *Extension) UseSubAgents(h host.SubAgentHost) {
	if e.src.rev != nil {
		e.src.rev.host = h
	}
}

// SetAnnounce implements host.Announcer.
func (e *Extension) SetAnnounce(fn func(string)) { e.announce = fn }

// SetToolsChanged implements host.ToolsChanger.
func (e *Extension) SetToolsChanged(fn func()) { e.src.changed = fn }

// Middleware looks for new repositories after each tool call. Any tool can
// make one, such as a shell running git worktree add, and the turn's diff
// needs its files as they were before the next call edits them.
func (e *Extension) Middleware() []agent.ToolMiddleware {
	return []agent.ToolMiddleware{func(ctx context.Context, info agent.ToolCallInfo, next agent.ToolCallFunc) (*core.ToolResult, error) {
		res, err := next(ctx, info)
		e.src.look(ctx)
		return res, err
	}}
}

// TurnStart snapshots each repository. A snapshot that fails leaves this turn
// unreported rather than failing it, since the turn's work doesn't depend on
// it.
func (e *Extension) TurnStart(ctx context.Context) error {
	before := e.src.startTurn(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.before = before
	return nil
}

// TurnEnd implements host.TurnEnder. It snapshots again, keeps the diff from
// TurnStart's snapshot, or from when a repository appeared during the turn,
// and announces its summary when anything changed. A
// failed or partial turn is reported too, since its writes happened all the
// same.
func (e *Extension) TurnEnd(ctx context.Context, _ *agent.TurnResult, _ error) {
	e.mu.Lock()
	before := e.before
	e.before = nil
	e.mu.Unlock()
	d, ok := e.src.endTurn(ctx, before)
	if !ok {
		return
	}
	e.mu.Lock()
	e.last, e.ended = d, true
	e.mu.Unlock()
	if !d.Empty() && e.announce != nil {
		e.announce("git: " + d.Summary() + "; /diff shows it")
	}
}

// LastTurn returns the most recent turn's changes. Before any turn has ended
// it returns the zero TurnDiff.
func (e *Extension) LastTurn() TurnDiff {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.last
}

// Commands adds /diff, which shows the last turn's changes ("/diff stat" for
// the summary alone).
func (e *Extension) Commands() []*host.Command {
	cmds := []*host.Command{{
		Name: "diff",
		Help: "show what the last turn changed in the workspace (/diff stat for files and line counts)",
		Run: func(_ context.Context, args string) (host.CmdResult, error) {
			return host.CmdResult{Kind: host.CmdMessage, Message: e.diffText(args)}, nil
		},
	}}
	if e.src.rev != nil {
		cmds = append(cmds, &host.Command{
			Name: "review",
			Help: "have a reviewer sub-agent check the uncommitted changes (/review base REF, /review commit REF, then in REPO for one of several, then -- instructions)",
			Run:  e.reviewCommand,
		})
	}
	return cmds
}

// reviewCommand runs a review outside any turn and shows its findings. The
// reviewer's events still reach the surfaces as a sub-agent's.
func (e *Extension) reviewCommand(ctx context.Context, args string) (host.CmdResult, error) {
	t, instr, err := parseReviewArgs(args)
	if err != nil {
		return host.CmdResult{Kind: host.CmdMessage, Message: err.Error()}, nil
	}
	_, rv, err := e.src.rev.review(ctx, t, instr)
	switch {
	case errors.Is(err, ErrNothingToReview):
		return host.CmdResult{Kind: host.CmdMessage, Message: "nothing to review: no changes in " + describeTarget(t)}, nil
	case err != nil:
		return host.CmdResult{}, err
	}
	return host.CmdResult{Kind: host.CmdMessage, Message: rv.render()}, nil
}

func (e *Extension) diffText(args string) string {
	e.mu.Lock()
	d, ended := e.last, e.ended
	e.mu.Unlock()
	switch {
	case !ended:
		return "no turn has ended yet"
	case d.Empty():
		return d.Summary()
	case strings.TrimSpace(args) == "stat":
		return d.Summary() + "\n" + d.Stat
	}
	return d.Summary() + "\n" + d.Patch
}
