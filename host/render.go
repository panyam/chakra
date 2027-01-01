package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/core"
)

// renderer maps the agent event stream onto the terminal, line-based so
// interleaved tool events from parallel calls are still readable. ANSI
// styling is suppressed when the resolved color decision is off (see
// envColorEnabled).
type renderer struct {
	out      io.Writer
	plain    bool
	thinking bool
	midText  bool
	// procTail holds each process's last unfinished line until the rest of it
	// arrives, so a line split across two events prints once.
	procTail map[string]string
	// result draws a tool's result (WithToolResults).
	result func(agent.ToolCall, *core.ToolResult) string
}

// newRenderer builds a terminal renderer. colorEnabled=false renders every
// line plain (no ANSI dim), for a --no-color / NO_COLOR / dumb-terminal caller.
func newRenderer(out io.Writer, colorEnabled bool) *renderer {
	return &renderer{out: out, plain: !colorEnabled}
}

// envColorEnabled resolves the color decision from the environment alone. It
// is off when NO_COLOR is present (any value, per no-color.org) or the
// terminal is TERM=dumb, and on otherwise. It is the surface-agnostic default.
// A CLI layers its own --no-color flag on top and threads the result via
// NewTerminalRendererColor.
func envColorEnabled() bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return true
}

func (r *renderer) dim(s string) string {
	if r.plain {
		return s
	}
	return "\x1b[2m" + s + "\x1b[0m"
}

// handle is the Runner emit callback.
func (r *renderer) handle(e agent.Event) {
	switch e.Kind {
	case agent.EventThinkingBegin:
		r.breakLine()
		r.thinking = true
		fmt.Fprint(r.out, r.dim("· thinking: "))
	case agent.EventThinkingDelta:
		// Stream the reasoning text itself (dimmed), so a reasoning model's
		// chain-of-thought is readable instead of a row of dots.
		fmt.Fprint(r.out, r.dim(e.Text))
	case agent.EventThinkingEnd:
		r.thinking = false
		fmt.Fprintln(r.out)
	case agent.EventTextDelta:
		r.thinking = false
		r.midText = true
		fmt.Fprint(r.out, e.Text)
	case agent.EventTextWithdrawn:
		// What a plain terminal printed can't be taken back, so a line says
		// that the text above it no longer counts. With Text set, it does.
		r.breakLine()
		what := "withdrawn"
		if e.Text != "" {
			what = "cut short"
		}
		fmt.Fprintf(r.out, "%s\n", r.dim("  ⌫ reply "+what+": "+snippet(e.Reason, 160)))
	case agent.EventToolBegin:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("⚙ "+e.ToolCall.Name+"("+compactJSON(e.ToolCall.Args)+")"))
	case agent.EventToolEnd:
		status := "✓"
		if e.ToolResult != nil && e.ToolResult.IsError {
			status = "✗"
		}
		head := "  " + status + " " + e.ToolCall.Name
		if r.result == nil {
			fmt.Fprintf(r.out, "%s\n", r.dim(head+": "+snippet(resultText(e.ToolResult), 100)))
			return
		}
		switch text := strings.Trim(r.result(*e.ToolCall, e.ToolResult), "\n"); {
		case text == "":
			fmt.Fprintf(r.out, "%s\n", r.dim(head))
		case !strings.Contains(text, "\n"):
			fmt.Fprintf(r.out, "%s%s\n", r.dim(head+": "), text)
		default:
			indent := "\n" + strings.Repeat(" ", ToolResultIndent)
			fmt.Fprintf(r.out, "%s%s%s\n", r.dim(head), indent, strings.ReplaceAll(text, "\n", indent))
		}
	case agent.EventToolError:
		fmt.Fprintf(r.out, "%s\n", r.dim("  ✗ "+e.ToolCall.Name+" failed: "+snippet(e.Error, 120)))
	case agent.EventToolDenied:
		fmt.Fprintf(r.out, "%s\n", r.dim("  ⃠ "+e.ToolCall.Name+" not permitted: "+snippet(e.Reason, 120)))
	case agent.EventToolCancelled:
		fmt.Fprintf(r.out, "%s\n", r.dim("  ◼ "+e.ToolCall.Name+" cancelled: "+snippet(e.Reason, 120)))
	case agent.EventToolUnavailable:
		fmt.Fprintf(r.out, "%s\n", r.dim("  ⊘ "+e.ToolCall.Name+" unavailable: "+snippet(e.Reason, 120)))
	case agent.EventSignal:
		fmt.Fprintf(r.out, "%s\n", r.dim("  ▲ signal "+string(e.Signal.Kind)+" from "+e.Signal.Source+": "+snippet(e.Signal.Note, 120)))
	case agent.EventPlan:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("plan:"))
		for _, l := range strings.Split(strings.TrimRight(e.Plan.String(), "\n"), "\n") {
			fmt.Fprintf(r.out, "%s\n", r.dim("  "+l))
		}
	case agent.EventStep:
		// Every model call sends one. Only a routed call has a name worth a
		// line, so an unrouted turn prints none of these.
		if e.Model == "" {
			return
		}
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim(fmt.Sprintf("↳ step %d on %s", e.Step, e.Model)))
	case agent.EventStuck:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("  ⟲ stuck: "+snippet(e.Stuck.String(), 120)))
	case agent.EventRetrieved:
		r.breakLine()
		line := fmt.Sprintf("  ⌕ retrieved: %d snippets, %d tokens", len(e.Retrieval.Injected), e.Retrieval.Tokens)
		if n := len(e.Retrieval.Failed); n > 0 {
			noun := "retriever"
			if n > 1 {
				noun = "retrievers"
			}
			line += fmt.Sprintf(", %d %s failed", n, noun)
		}
		fmt.Fprintf(r.out, "%s\n", r.dim(line))
	case agent.EventRefusalFree:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("  ↺ refused, no step used: "+snippet(e.Reason, 120)))
	case agent.EventTurnContinued:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("  ↻ not done yet: "+snippet(e.Reason, 120)))
	case agent.EventError:
		r.breakLine()
	}
}

// approvalMode reports the host's current approval disposition (the /approve
// command). A nil policy means the gate is off (every call runs).
func (r *renderer) approvalMode(p *ApprovalStatus) {
	if p == nil {
		fmt.Fprintf(r.out, "%s\n", r.dim("approval: off (every tool call runs)"))
		return
	}
	fmt.Fprintf(r.out, "%s\n", r.dim("approval: "+p.Mode))
}

// serverList renders /servers: each MCP server and its connection state.
func (r *renderer) serverList(servers []ServerStatus) {
	if len(servers) == 0 {
		fmt.Fprintf(r.out, "%s\n", r.dim("servers: none configured"))
		return
	}
	for _, s := range servers {
		line := fmt.Sprintf("  %-14s %s", s.ID, s.State)
		if s.Required {
			line += " (required)"
		}
		if s.CanLogin {
			line += " (login available)"
		}
		if s.Err != nil {
			line += ": " + s.Err.Error()
		}
		fmt.Fprintf(r.out, "%s\n", r.dim(line))
	}
}

// serverState renders one HostServerStateChanged transition.
func (r *renderer) serverState(id, state, errMsg string) {
	line := "server " + id + ": " + state
	if errMsg != "" {
		line += " (" + errMsg + ")"
	}
	fmt.Fprintf(r.out, "%s\n", r.dim(line))
}

func (r *renderer) breakLine() {
	if r.midText {
		fmt.Fprintln(r.out)
		r.midText = false
	}
}

func (r *renderer) turnDone(res *agent.TurnResult) {
	r.breakLine()
	fmt.Fprintf(r.out, "%s\n", r.dim(fmt.Sprintf("— %d step(s), %d in / %d out tokens", res.Steps, res.Usage.InputTokens, res.Usage.OutputTokens)))
	for _, why := range res.Unverified {
		// The first line says which check and why. The rest is the check's
		// output, and it can be long.
		first, _, _ := strings.Cut(why, "\n")
		fmt.Fprintf(r.out, "%s\n", "unverified: "+first)
	}
}

func (r *renderer) turnFailed(err error) {
	r.breakLine()
	fmt.Fprintf(r.out, "%s\n", "error: "+err.Error())
}

func (r *renderer) prompt() {
	fmt.Fprint(r.out, "> ")
}

func (r *renderer) toolList(defs []core.ToolDef) {
	for _, d := range defs {
		fmt.Fprintf(r.out, "  %-28s %s\n", d.Name, snippet(d.Description, 80))
	}
	fmt.Fprintf(r.out, "%s\n", r.dim(fmt.Sprintf("— %d tool(s)", len(defs))))
}

func (r *renderer) history(msgs []agent.Message) {
	for _, m := range msgs {
		text := m.Text
		if text == "" && len(m.ToolCalls) > 0 {
			text = fmt.Sprintf("(%d tool call(s))", len(m.ToolCalls))
		}
		fmt.Fprintf(r.out, "  [%s] %s\n", m.Role, snippet(text, 100))
	}
}

func compactJSON(raw core.RawJSON) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw.Raw()); err != nil {
		return string(raw.Raw())
	}
	return snippet(buf.String(), 80)
}

func resultText(res *core.ToolResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, " ")
}

// snippet is the start of s on one line. The text can come from a tool or a
// server, so it drops control characters, which could move the cursor.
func snippet(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (r *renderer) skillsLoaded(serverID string, ok, skipped int) {
	line := fmt.Sprintf("skills: %d loaded from %s", ok, serverID)
	if skipped > 0 {
		line += fmt.Sprintf(", %d skipped", skipped)
	}
	fmt.Fprintf(r.out, "%s\n", r.dim(line))
}

func (r *renderer) skillSkipped(serverID, uri string, err error) {
	fmt.Fprintf(r.out, "warning: skill %s from %s not injected: %v\n", uri, serverID, err)
}

func (r *renderer) health(h *provider.ProviderHealth) {
	if h == nil {
		fmt.Fprintf(r.out, "%s\n", r.dim("health: single provider, no failover configured"))
		return
	}
	line := fmt.Sprintf("health: active=%s consecutive_failures=%d", h.Active, h.ConsecutiveFailures)
	if h.LastError != "" {
		line += " last_error=" + snippet(h.LastError, 80)
	}
	fmt.Fprintf(r.out, "%s\n", r.dim(line))
}

func (r *renderer) triggerFired(label string) {
	fmt.Fprintf(r.out, "\n%s\n", r.dim("· trigger: "+label))
}

func (r *renderer) eventDropped(serverID, name string) {
	fmt.Fprintf(r.out, "%s\n", r.dim("warning: event buffer full, dropped "+name+" from "+serverID))
}

func (r *renderer) taskStatus(dt *core.DetailedTask) {
	if dt.Status == core.TaskWorking {
		return // polling noise; begin/end and pauses are the signal
	}
	fmt.Fprintf(r.out, "%s\n", r.dim("  · task "+dt.TaskID+": "+string(dt.Status)))
}

func (r *renderer) taskDetached(t *TaskSnapshot) {
	fmt.Fprintf(r.out, "%s\n", r.dim("· task "+t.TaskID+" ("+t.Tool+") moved to background; /tasks to manage"))
}

func (r *renderer) taskCompleted(t *TaskSnapshot) {
	outcome := string(t.Status)
	switch {
	case t.Error != "" && t.Status == core.TaskFailed:
		outcome = "failed: " + snippet(t.Error, 80)
	case t.Error != "":
		outcome = "ended: " + snippet(t.Error, 80)
	case t.Status == core.TaskCompleted:
		outcome = "completed: " + snippet(t.Result, 80)
	}
	fmt.Fprintf(r.out, "%s\n", r.dim("· task "+t.TaskID+" ("+t.Tool+") "+outcome))
}

func (r *renderer) taskList(tasks []TaskSnapshot) {
	if len(tasks) == 0 {
		fmt.Fprintf(r.out, "%s\n", r.dim("no background tasks"))
		return
	}
	for _, t := range tasks {
		fmt.Fprintf(r.out, "  %-12s %-20s %-16s %s\n", t.TaskID, t.Tool, t.Status, time.Since(t.StartedAt).Round(time.Second))
	}
}

func (r *renderer) session(runID string) {
	if runID == "" {
		fmt.Fprintf(r.out, "%s\n", r.dim("session: persistence off (no RunStore configured or no turn yet)"))
		return
	}
	fmt.Fprintf(r.out, "%s\n", r.dim("session: "+runID))
}

func (r *renderer) sessionWarn(err error) {
	fmt.Fprintf(r.out, "%s\n", r.dim("session: persistence degraded: "+err.Error()))
}

func (r *renderer) providers(names []string, active string) {
	if len(names) == 0 {
		fmt.Fprintf(r.out, "%s\n", r.dim("providers: none configured (using the single --model)"))
		return
	}
	for _, n := range names {
		marker := "  "
		if n == active {
			marker = "▸ "
		}
		fmt.Fprintf(r.out, "%s\n", r.dim(marker+n))
	}
}

func (r *renderer) sessions(runs []agent.RunInfo, active string) {
	if len(runs) == 0 {
		fmt.Fprintf(r.out, "%s\n", r.dim("no sessions yet"))
		return
	}
	for _, s := range runs {
		marker := "  "
		if s.ID == active {
			marker = "▸ "
		}
		line := fmt.Sprintf("%s%-20s %d msg", marker, s.ID, s.MessageCount)
		if s.ParentID != "" {
			line += fmt.Sprintf("  (forked from %s @%d)", s.ParentID, s.ForkPoint)
		}
		fmt.Fprintf(r.out, "%s\n", r.dim(line))
	}
}

// command renders a CmdResult by dispatching to the shape-specific
// renderer for its Kind. It is the terminal implementation of the structured
// command output. A web surface would serialize the CmdResult instead.
func (r *renderer) command(res CmdResult) {
	switch res.Kind {
	case CmdMessage:
		fmt.Fprintf(r.out, "%s\n", r.dim(res.Message))
	case CmdProviders:
		r.providers(res.Providers, res.ActiveProvider)
	case CmdSession:
		r.session(res.RunID)
	case CmdSessions:
		r.sessions(res.Sessions, res.RunID)
		if res.SessionsNote != "" {
			fmt.Fprintf(r.out, "%s\n", r.dim(res.SessionsNote))
		}
	case CmdTools:
		r.toolList(res.Tools)
	case CmdHistory:
		r.history(res.Messages)
	case CmdHealth:
		r.health(res.Health)
	case CmdTasks:
		r.taskList(res.Tasks)
	case CmdApproval:
		r.approvalMode(res.Approval)
	case CmdServers:
		r.serverList(res.Servers)
	case CmdServerTools:
		fmt.Fprintf(r.out, "%s\n", r.dim("tools on "+res.ServerID))
		r.toolList(res.Tools)
	case CmdQuit:
		// nothing to render; the loop exits
	}
}

// On implements Observer by rendering the host's HostEvent stream to the
// terminal. It dispatches each kind to the shape-specific formatter. The
// formatters are unchanged, so behavior is identical to the pre-seam
// direct calls.
func (r *renderer) On(ev HostEvent) {
	switch ev.Kind {
	case HostRunnerEvent:
		r.handle(ev.RunnerEvent)
	case HostCommandResult:
		r.command(ev.Command)
	case HostTurnDone:
		r.turnDone(ev.Result)
	case HostTurnFailed:
		r.turnFailed(errors.New(ev.Err))
	case HostTurnCancelled:
		r.breakLine()
		fmt.Fprintf(r.out, "%s\n", r.dim("turn cancelled"))
	case HostSessionChanged:
		r.session(ev.RunID)
	case HostSessionWarn:
		r.sessionWarn(errors.New(ev.Err))
	case HostTriggerFired:
		r.triggerFired(ev.Label)
	case HostSessionMessage:
		if ev.SessionMessage != nil {
			r.breakLine()
			fmt.Fprintf(r.out, "%s\n", r.dim("✉ "+ev.SessionMessage.String()))
		}
	case HostSessionUpdated:
		// This terminal's own command already printed its result.
		if ev.By != localSurface {
			r.breakLine()
			fmt.Fprintf(r.out, "%s\n", r.dim(ev.UpdateText()))
		}
	case HostSkillsLoaded:
		r.skillsLoaded(ev.ServerID, ev.Loaded, ev.Skipped)
	case HostSkillSkipped:
		r.skillSkipped(ev.ServerID, ev.URI, errors.New(ev.Err))
	case HostEventDropped:
		r.eventDropped(ev.ServerID, ev.EventName)
	case HostTaskStatus:
		r.taskStatus(ev.TaskStatus)
	case HostTaskDetached:
		r.taskDetached(ev.Task)
	case HostTaskCompleted:
		r.taskCompleted(ev.Task)
	case HostMessage:
		r.breakLine() // a message can arrive mid-text, as a TurnEnder's does
		fmt.Fprintf(r.out, "%s\n", r.dim(ev.Message))
	case HostServerStateChanged:
		r.serverState(ev.ServerID, ev.ServerState, ev.Err)
	case HostSubAgentEvent:
		r.subAgent(ev.SubAgent)
	case HostProcessOutput:
		r.processOutput(ev.ProcessOutput)
	case HostHandoff:
		fmt.Fprintf(r.out, "%s\n", r.dim("→ handed off to "+ev.To))
	}
}

// gutter renders a dim border-left tree indent for a sub-agent at the given
// depth (1 = top-level persona, 2 = nested), so delegation reads as a tree
// rather than flat two-space indentation (issue 1063 B4).
func (r *renderer) gutter(depth int) string {
	if depth < 1 {
		return ""
	}
	return r.dim(strings.Repeat("│ ", depth))
}

// subAgent renders a persona's nested activity, meaning the tools it calls
// (name + compact args) and its final answer. Each line sits under a
// border-left gutter keyed to depth and is tagged by scope. Other lifecycle
// events (deltas, turn boundaries) are omitted to keep the nested transcript
// terse.
func (r *renderer) subAgent(sa agent.SubAgentEvent) {
	g := r.gutter(sa.Depth)
	switch sa.Event.Kind {
	case agent.EventToolBegin:
		if tc := sa.Event.ToolCall; tc != nil {
			line := "[" + sa.Scope + "] · " + tc.Name
			if args := compactJSON(tc.Args); args != "" && args != "{}" {
				line += "(" + args + ")"
			}
			fmt.Fprintf(r.out, "%s%s\n", g, r.dim(line))
		}
	case agent.EventTurnEnd:
		if sa.Event.Result != nil && sa.Event.Result.Text != "" {
			fmt.Fprintf(r.out, "%s%s\n", g, r.dim("["+sa.Scope+"] → "+snippet(sa.Event.Result.Text, 200)))
		}
	}
}

// processOutput prints a running process's output as dim lines tagged with
// its id, one line at a time.
func (r *renderer) processOutput(o *ProcessOutput) {
	if o == nil {
		return
	}
	r.breakLine()
	tag := "[" + o.ID + "] "
	if o.Dropped > 0 {
		fmt.Fprintf(r.out, "%s\n", r.dim(fmt.Sprintf("%s... %d bytes dropped ...", tag, o.Dropped)))
	}
	if r.procTail == nil {
		r.procTail = map[string]string{}
	}
	text := r.procTail[o.ID] + o.Text
	delete(r.procTail, o.ID)
	lines := strings.Split(text, "\n")
	if last := lines[len(lines)-1]; last != "" && !o.Exited {
		r.procTail[o.ID] = last
	}
	lines = lines[:len(lines)-1]
	if o.Exited && text != "" && !strings.HasSuffix(text, "\n") {
		lines = append(lines, text[strings.LastIndex(text, "\n")+1:])
	}
	for _, l := range lines {
		fmt.Fprintf(r.out, "%s\n", r.dim(tag+l))
	}
	if o.Paused {
		fmt.Fprintf(r.out, "%s\n", r.dim(tag+"output streaming paused; the model still reads it"))
	}
	if o.Exited {
		fmt.Fprintf(r.out, "%s\n", r.dim(fmt.Sprintf("[%s exited %d]", o.ID, o.ExitCode)))
	}
}
