package host

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	agent "github.com/panyam/chakra"

	"github.com/panyam/chakra/memory"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// sessionsResult builds the CmdSessions result for the /sessions picker: the
// runs on this page, the active run, and a footer note.
func sessionsResult(a *App, runs []agent.RunInfo, note string) CmdResult {
	return CmdResult{Kind: CmdSessions, Sessions: runs, RunID: a.RunID(), SessionsNote: note}
}

// sessionsFooter is the hint under a page of sessions: how many showed and how
// to page / search / resume.
func sessionsFooter(shown int, hasMore bool, _ string) string {
	f := fmt.Sprintf("%d shown", shown)
	if hasMore {
		f += " · /sessions more for older"
	}
	return f + " · /sessions find <text> to search · /sessions <id> to resume"
}

// CmdKind tags a CmdResult so a surface renders it without re-parsing.
// One kind per distinct command output shape.
type CmdKind string

const (
	// CmdMessage is a plain informational or confirmation line (Message).
	CmdMessage CmdKind = "message"
	// CmdProviders lists model connections (Providers + ActiveProvider).
	CmdProviders CmdKind = "providers"
	// CmdSession reports the active run id (RunID; empty = persistence off).
	CmdSession CmdKind = "session"
	// CmdSessions lists persisted sessions (Sessions + RunID = active).
	CmdSessions CmdKind = "sessions"
	// CmdTools lists the merged tool set (Tools).
	CmdTools CmdKind = "tools"
	// CmdHistory dumps the conversation so far (Messages).
	CmdHistory CmdKind = "history"
	// CmdHealth reports provider failover state (Health; nil = no backup).
	CmdHealth CmdKind = "health"
	// CmdTasks lists background tasks (Tasks).
	CmdTasks CmdKind = "tasks"
	// CmdApproval reports the approval policy (Approval; nil = gate off).
	CmdApproval CmdKind = "approval"
	// CmdServers lists the MCP servers and their connection state (Servers).
	CmdServers CmdKind = "servers"
	// CmdServerTools lists one server's own tools (Tools + ServerID = which).
	CmdServerTools CmdKind = "server-tools"
	// CmdQuit signals the loop to exit (Quit true).
	CmdQuit CmdKind = "quit"
)

// CmdResult is the structured outcome of a command, rendered by the
// surface (terminal today, a web client later) rather than printed by the
// command. Only the fields for the result's Kind are set. Commands return
// data rather than printing to an io.Writer, so every surface can reuse
// one command set. The data is a snapshot that survives JSON, so a surface in
// another process renders the same thing (#5). Issue 992, the
// render-seam follow-up, folds these into the unified HostEvent stream.
type CmdResult struct {
	Kind    CmdKind
	Message string

	// Changed says in one line what the command changed for everybody on the
	// session, such as "model: claude". Dispatch announces it as a
	// HostSessionUpdated. Empty means the command only read something.
	Changed string

	Providers      []string
	ActiveProvider string
	RunID          string
	Tools          []core.ToolDef
	Messages       []agent.Message
	Health         *provider.ProviderHealth
	Tasks          []TaskSnapshot
	Approval       *ApprovalStatus
	Sessions       []agent.RunInfo
	SessionsNote   string
	Servers        []ServerStatus
	ServerID       string // the server a CmdServerTools result scopes to
	Quit           bool
}

// ServerStatus is one MCP server's state for the /mcp view. It holds the
// client-layer connection status plus the host-layer CanLogin. CanLogin is
// true when an interactive oauth auth type is configured, so a needs-login
// server can be logged in. The struct is host-layer because CanLogin is a
// config fact the client layer does not carry.
type ServerStatus struct {
	client.MemberStatus
	CanLogin bool
}

// Command is one slash command. Run receives the raw argument string
// (everything after the command word, trimmed) and returns a structured
// result. When Complete is set, it offers argument completions for a
// prefix, and the TUI tab-palette (issue 987) calls it. Nil means no
// argument completion.
type Command struct {
	Name     string
	Aliases  []string
	Help     string
	Run      func(ctx context.Context, args string) (CmdResult, error)
	Complete func(prefix string) []string
}

// CommandRegistry holds the slash commands a surface dispatches. It is the
// single source of the command set. The REPL, the future TUI palette, and
// a web dispatcher all read from one registry, so a new command registered
// once appears on every surface.
type CommandRegistry struct {
	cmds  map[string]*Command // keyed by name and every alias
	names []string            // canonical names, registration order
}

// newCommandRegistry returns an empty registry.
func newCommandRegistry() *CommandRegistry {
	return &CommandRegistry{cmds: map[string]*Command{}}
}

// Register adds c under its name and aliases. A duplicate name or alias
// overwrites, and the last registration wins, so a surface can shadow a
// default.
func (r *CommandRegistry) Register(c *Command) {
	if _, seen := r.cmds[c.Name]; !seen {
		r.names = append(r.names, c.Name)
	}
	r.cmds[c.Name] = c
	for _, a := range c.Aliases {
		r.cmds[a] = c
	}
}

// Lookup resolves a command by name or alias (the leading "/" stripped).
func (r *CommandRegistry) Lookup(name string) (*Command, bool) {
	c, ok := r.cmds[strings.TrimPrefix(name, "/")]
	return c, ok
}

// Names returns the canonical command names in registration order.
func (r *CommandRegistry) Names() []string {
	return append([]string(nil), r.names...)
}

// Match returns the canonical names beginning with prefix (the "/" is
// optional), sorted. The TUI palette uses it for command-name completion.
func (r *CommandRegistry) Match(prefix string) []string {
	prefix = strings.TrimPrefix(prefix, "/")
	var out []string
	for _, n := range r.names {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Dispatch parses a "/name args" line, looks the command up, and runs it.
// A line that is not a known command returns (CmdResult{}, ErrUnknownCommand)
// so the caller can distinguish "not a command, treat as a turn" from a
// command that failed.
func (a *App) Dispatch(ctx context.Context, line string) (CmdResult, error) {
	return a.DispatchWith(ctx, line, DispatchOptions{})
}

// DispatchOptions says who runs a slash command.
type DispatchOptions struct {
	// By is the client's label, such as "terminal" or "phone". Every client
	// sees it on the HostSessionUpdated that the command causes.
	By string
	// ClientMessageID is an id the client made for this command. It comes back
	// on that event, so the client knows its own change. It doesn't stop a
	// command sent twice from running twice.
	ClientMessageID string
}

// DispatchWith is Dispatch with the client that runs the command. When the
// command changed the session (CmdResult.Changed), every observer gets a
// HostSessionUpdated before DispatchWith returns.
func (a *App) DispatchWith(ctx context.Context, line string, opts DispatchOptions) (CmdResult, error) {
	line = strings.TrimSpace(line)
	word, args, _ := strings.Cut(line, " ")
	cmd, ok := a.commands.Lookup(word)
	if !ok {
		return CmdResult{}, ErrUnknownCommand
	}
	res, err := cmd.Run(ctx, strings.TrimSpace(args))
	if err == nil && res.Changed != "" {
		a.announceUpdate(res.Changed, opts)
	}
	return res, err
}

// Commands exposes the registry so a surface can list commands or drive
// tab-completion.
func (a *App) Commands() *CommandRegistry { return a.commands }

// ErrUnknownCommand is returned by Dispatch when the line is not a
// registered command (so the caller treats it as a conversational turn,
// not an error to surface).
var ErrUnknownCommand = errUnknownCommand{}

type errUnknownCommand struct{}

func (errUnknownCommand) Error() string { return "host: unknown command" }

// registerBuiltinCommands populates the registry with the standard slash
// commands, each binding an App method and returning a structured result.
// Surface-agnostic: no rendering happens here.
func (a *App) registerBuiltinCommands() {
	r := newCommandRegistry()
	msg := func(s string) (CmdResult, error) { return CmdResult{Kind: CmdMessage, Message: s}, nil }

	r.Register(&Command{Name: "quit", Aliases: []string{"exit"}, Help: "exit agentchat",
		Run: func(context.Context, string) (CmdResult, error) { return CmdResult{Kind: CmdQuit, Quit: true}, nil }})

	r.Register(&Command{Name: "tools", Help: "list the merged tool set",
		Run: func(ctx context.Context, _ string) (CmdResult, error) {
			defs, err := a.sources.Tools(ctx)
			if err != nil {
				return CmdResult{}, err
			}
			if defs, err = a.toolsFor(ctx, "", defs); err != nil {
				return CmdResult{}, err
			}
			return CmdResult{Kind: CmdTools, Tools: defs}, nil
		}})

	r.Register(&Command{Name: "history", Help: "show the conversation so far",
		Run: func(context.Context, string) (CmdResult, error) {
			return CmdResult{Kind: CmdHistory, Messages: a.history}, nil
		}})

	r.Register(&Command{Name: "memory", Help: "show working memory (the model's remember/recall scratchpad)",
		Run: func(ctx context.Context, _ string) (CmdResult, error) {
			if a.memory == nil {
				return msg("working memory is off (enable with Config.Memory)")
			}
			summary, err := a.memory.Summary(ctx, memory.SummaryOptions{})
			if err != nil {
				return CmdResult{}, err
			}
			if summary == "" {
				return msg("working memory is empty")
			}
			return msg(summary)
		}})

	r.Register(&Command{Name: "health", Help: "show model failover state",
		Run: func(context.Context, string) (CmdResult, error) {
			return CmdResult{Kind: CmdHealth, Health: a.health()}, nil
		}})

	r.Register(&Command{Name: "tasks", Help: "list background tasks; /tasks cancel <id>",
		Run: func(_ context.Context, args string) (CmdResult, error) {
			if id, ok := strings.CutPrefix(args, "cancel "); ok {
				a.cancelTask(strings.TrimSpace(id))
				return msg("cancel requested for " + strings.TrimSpace(id))
			}
			return CmdResult{Kind: CmdTasks, Tasks: a.snapshotTasks()}, nil
		}})

	r.Register(&Command{Name: "approve", Help: "show or set approval mode (allow | reversible-auto | read-only-auto | ask)",
		Run: func(_ context.Context, args string) (CmdResult, error) {
			var changed string
			if args != "" && a.approval != nil {
				mode := parseApprovalMode(args)
				if a.switchApproval(mode) {
					changed = "approval mode: " + approvalModeName(mode)
				}
			}
			// Message says the same as Approval, for a surface that shows
			// only text (issue 71).
			if a.approval == nil {
				return CmdResult{Kind: CmdApproval, Message: "approval gate off"}, nil
			}
			mode := approvalModeName(a.approval.DefaultMode())
			return CmdResult{Kind: CmdApproval, Approval: &ApprovalStatus{Mode: mode}, Message: "approval mode: " + mode, Changed: changed}, nil
		}})

	r.Register(&Command{Name: "compact-at", Help: "show or set how many tokens the conversation may reach before older messages are summarized, for this connection: /compact-at [150k | off]",
		Run: func(_ context.Context, args string) (CmdResult, error) {
			if args == "" {
				return msg(a.compactAtText())
			}
			n, err := parseTokens(args)
			if err != nil {
				return CmdResult{}, err
			}
			changed, err := a.switchCompactAt(n, true)
			if err != nil {
				return CmdResult{}, err
			}
			text := a.compactAtText()
			res := CmdResult{Kind: CmdMessage, Message: text + a.compactWarning()}
			if changed {
				res.Changed = text
			}
			return res, nil
		}})

	r.Register(&Command{Name: "servers", Aliases: []string{"mcp"}, Help: "list MCP servers and their state; /servers reconnect <name> retries one; /servers tools <name> lists one server's tools",
		Run: func(ctx context.Context, args string) (CmdResult, error) {
			if id, ok := strings.CutPrefix(args, "reconnect "); ok {
				id = strings.TrimSpace(id)
				a.ReconnectServer(id)
				return CmdResult{Kind: CmdMessage, Message: "reconnect requested for " + id}, nil
			}
			if id, ok := strings.CutPrefix(args, "tools "); ok {
				id = strings.TrimSpace(id)
				defs, found, err := a.ServerTools(ctx, id)
				if err != nil {
					return CmdResult{}, err
				}
				if !found {
					return CmdResult{Kind: CmdMessage, Message: "no ready server named " + id}, nil
				}
				return CmdResult{Kind: CmdServerTools, ServerID: id, Tools: defs}, nil
			}
			if id, ok := strings.CutPrefix(args, "login "); ok {
				id = strings.TrimSpace(id)
				if !a.canLogin(id) {
					return CmdResult{Kind: CmdMessage, Message: "server " + id + " has no interactive (oauth) auth type to log in with"}, nil
				}
				a.LoginServer(id)
				return CmdResult{Kind: CmdMessage, Message: "login started for " + id}, nil
			}
			var st []ServerStatus
			if a.servers.group != nil {
				for _, ms := range a.servers.group.Status() {
					st = append(st, ServerStatus{MemberStatus: ms, CanLogin: a.canLogin(ms.ID)})
				}
			}
			return CmdResult{Kind: CmdServers, Servers: st}, nil
		},
		Complete: func(prefix string) []string {
			var out []string
			for _, sub := range []string{"reconnect", "tools", "login"} {
				if strings.HasPrefix(sub, prefix) {
					out = append(out, sub)
				}
			}
			if a.servers.group != nil {
				for _, st := range a.servers.group.Status() {
					if strings.HasPrefix(st.ID, prefix) {
						out = append(out, st.ID)
					}
				}
			}
			return out
		}})

	r.Register(&Command{Name: "session", Help: "show the active session id",
		Run: func(context.Context, string) (CmdResult, error) {
			return CmdResult{Kind: CmdSession, RunID: a.RunID()}, nil
		}})

	r.Register(&Command{Name: "sessions", Help: "list recent sessions; 'more' pages, 'find <text>' searches, '<id>' resumes",
		Run: func(ctx context.Context, args string) (CmdResult, error) {
			args = strings.TrimSpace(args)
			switch {
			case args == "":
				page, err := a.SessionsPage(ctx, "")
				if err != nil {
					return CmdResult{}, err
				}
				return sessionsResult(a, page.Runs, sessionsFooter(len(page.Runs), page.HasMore, "")), nil
			case args == "more":
				page, err := a.PageMore(ctx)
				if err != nil {
					return CmdResult{}, err
				}
				if len(page.Runs) == 0 {
					return CmdResult{Kind: CmdMessage, Message: "no more sessions"}, nil
				}
				return sessionsResult(a, page.Runs, sessionsFooter(len(page.Runs), page.HasMore, "")), nil
			case strings.HasPrefix(args, "find "):
				q := strings.TrimSpace(strings.TrimPrefix(args, "find "))
				infos, err := a.SearchSessions(ctx, q)
				if err != nil {
					return CmdResult{}, err
				}
				return sessionsResult(a, infos, fmt.Sprintf("%d match(es) for %q", len(infos), q)), nil
			default:
				// resume by id
				if err := a.Resume(ctx, args); err != nil {
					return CmdResult{}, err
				}
				return CmdResult{Kind: CmdSession, RunID: args}, nil
			}
		},
		Complete: func(prefix string) []string {
			var out []string
			for _, sub := range []string{"more", "find"} {
				if strings.HasPrefix(sub, prefix) {
					out = append(out, sub)
				}
			}
			infos, err := a.Sessions(context.Background())
			if err != nil {
				return out
			}
			for _, r := range infos {
				if strings.HasPrefix(r.ID, prefix) {
					out = append(out, r.ID)
				}
			}
			return out
		}})

	r.Register(&Command{Name: "add-dir", Help: "add a workspace root for this session, for files, exec and file inputs: /add-dir <path>",
		Run: func(ctx context.Context, args string) (CmdResult, error) {
			if strings.TrimSpace(args) == "" {
				return CmdResult{}, errors.New("usage: /add-dir <path>")
			}
			before := 0
			if a.roots != nil {
				before = len(a.roots.dirs())
			}
			if err := a.AddRoot(ctx, args); err != nil {
				return CmdResult{}, err
			}
			dirs := a.roots.dirs()
			res := CmdResult{Kind: CmdMessage, Message: "workspace roots: " + strings.Join(dirs, ", ")}
			if len(dirs) > before {
				res.Changed = "added folder " + dirs[len(dirs)-1]
			}
			return res, nil
		}})

	r.Register(&Command{Name: "resume", Help: "switch to an existing session: /resume <id>",
		Run: func(ctx context.Context, args string) (CmdResult, error) {
			if err := a.resume(ctx, args); err != nil {
				return CmdResult{}, err
			}
			return CmdResult{Kind: CmdSession, RunID: args, Changed: runChanged(args)}, nil
		}})

	r.Register(&Command{Name: "fork", Help: "fork the current session: /fork [new-id]",
		Run: func(ctx context.Context, args string) (CmdResult, error) {
			id, err := a.fork(ctx, args, 0)
			if err != nil {
				return CmdResult{}, err
			}
			return CmdResult{Kind: CmdSession, RunID: id, Changed: runChanged(id)}, nil
		}})

	r.Register(&Command{Name: "provider", Help: "list or switch model connections: /provider [name]",
		Run: func(_ context.Context, args string) (CmdResult, error) {
			var changed string
			if args != "" {
				label, isNew, err := a.switchProvider(args, true)
				if err != nil {
					return CmdResult{}, err
				}
				if isNew {
					changed = "model: " + label
				}
			}
			names, active := a.Providers()
			return CmdResult{Kind: CmdProviders, Providers: names, ActiveProvider: active, Changed: changed}, nil
		},
		Complete: func(prefix string) []string {
			names, _ := a.Providers()
			var out []string
			for _, n := range names {
				if strings.HasPrefix(n, prefix) {
					out = append(out, n)
				}
			}
			return out
		}})

	a.commands = r
}
