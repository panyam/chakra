package wire

import (
	"errors"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/provider"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// CommandToProto returns the message for a slash command's result.
func CommandToProto(r host.CmdResult) *webv1.CommandResult {
	m := command(r)
	fixUTF8(m.ProtoReflect())
	return m
}

func command(r host.CmdResult) *webv1.CommandResult {
	m := &webv1.CommandResult{Kind: string(r.Kind), Message: r.Message, Quit: r.Quit, Changed: r.Changed}
	switch r.Kind {
	case host.CmdProviders:
		m.Result = &webv1.CommandResult_Providers{Providers: &webv1.ProviderList{Names: r.Providers, Active: r.ActiveProvider}}
	case host.CmdSession:
		m.Result = &webv1.CommandResult_Session{Session: &webv1.CurrentRun{RunId: r.RunID}}
	case host.CmdSessions:
		m.Result = &webv1.CommandResult_Sessions{Sessions: &webv1.RunList{Runs: each(r.Sessions, RunToProto), ActiveRunId: r.RunID, Note: r.SessionsNote}}
	case host.CmdTools:
		m.Result = &webv1.CommandResult_Tools{Tools: &webv1.ToolList{Tools: each(r.Tools, toolDef)}}
	case host.CmdHistory:
		m.Result = &webv1.CommandResult_History{History: &webv1.History{Messages: each(r.Messages, message)}}
	case host.CmdHealth:
		if h := r.Health; h != nil {
			m.Result = &webv1.CommandResult_Health{Health: &webv1.ProviderHealth{
				Active: h.Active, ConsecutiveFailures: int32(h.ConsecutiveFailures), LastError: h.LastError, LastFailureAt: stamp(h.LastFailureAt),
			}}
		}
	case host.CmdTasks:
		m.Result = &webv1.CommandResult_Tasks{Tasks: &webv1.TaskList{Tasks: each(r.Tasks, func(t host.TaskSnapshot) *webv1.BackgroundTask { return backgroundTask(&t) })}}
	case host.CmdApproval:
		if r.Approval != nil {
			m.Result = &webv1.CommandResult_Approval{Approval: &webv1.ApprovalStatus{Mode: r.Approval.Mode}}
		}
	case host.CmdServers:
		m.Result = &webv1.CommandResult_Servers{Servers: &webv1.ServerList{Servers: each(r.Servers, serverStatus)}}
	case host.CmdServerTools:
		m.Result = &webv1.CommandResult_ServerTools{ServerTools: &webv1.ServerTools{ServerId: r.ServerID, Tools: each(r.Tools, toolDef)}}
	}
	return m
}

// CommandFromProto returns the command result a message stands for.
func CommandFromProto(m *webv1.CommandResult) host.CmdResult {
	r := host.CmdResult{Kind: host.CmdKind(m.GetKind()), Message: m.GetMessage(), Quit: m.GetQuit(), Changed: m.GetChanged()}
	switch v := m.GetResult().(type) {
	case *webv1.CommandResult_Providers:
		r.Providers, r.ActiveProvider = v.Providers.GetNames(), v.Providers.GetActive()
	case *webv1.CommandResult_Session:
		r.RunID = v.Session.GetRunId()
	case *webv1.CommandResult_Sessions:
		r.Sessions, r.RunID, r.SessionsNote = each(v.Sessions.GetRuns(), toRun), v.Sessions.GetActiveRunId(), v.Sessions.GetNote()
	case *webv1.CommandResult_Tools:
		r.Tools = each(v.Tools.GetTools(), toToolDef)
	case *webv1.CommandResult_History:
		r.Messages = each(v.History.GetMessages(), toMessage)
	case *webv1.CommandResult_Health:
		h := v.Health
		r.Health = &provider.ProviderHealth{Active: h.GetActive(), ConsecutiveFailures: int(h.GetConsecutiveFailures()), LastError: h.GetLastError(), LastFailureAt: toTime(h.GetLastFailureAt())}
	case *webv1.CommandResult_Tasks:
		r.Tasks = each(v.Tasks.GetTasks(), func(t *webv1.BackgroundTask) host.TaskSnapshot { return *toBackgroundTask(t) })
	case *webv1.CommandResult_Approval:
		r.Approval = &host.ApprovalStatus{Mode: v.Approval.GetMode()}
	case *webv1.CommandResult_Servers:
		r.Servers = each(v.Servers.GetServers(), toServerStatus)
	case *webv1.CommandResult_ServerTools:
		r.ServerID, r.Tools = v.ServerTools.GetServerId(), each(v.ServerTools.GetTools(), toToolDef)
	}
	return r
}

// RunToProto returns the message for a saved run.
func RunToProto(r agent.RunInfo) *webv1.RunInfo {
	return &webv1.RunInfo{
		RunId: r.ID, ParentId: r.ParentID, ForkPoint: int32(r.ForkPoint), CreatedAt: stamp(r.CreatedAt), UpdatedAt: stamp(r.UpdatedAt),
		MessageCount: int32(r.MessageCount), Labels: r.Labels,
	}
}

func toRun(m *webv1.RunInfo) agent.RunInfo {
	return agent.RunInfo{
		ID: m.GetRunId(), ParentID: m.GetParentId(), ForkPoint: int(m.GetForkPoint()), CreatedAt: toTime(m.GetCreatedAt()), UpdatedAt: toTime(m.GetUpdatedAt()),
		MessageCount: int(m.GetMessageCount()), Labels: m.GetLabels(),
	}
}

func backgroundTask(t *host.TaskSnapshot) *webv1.BackgroundTask {
	if t == nil {
		return nil
	}
	return &webv1.BackgroundTask{TaskId: t.TaskID, Tool: t.Tool, StartedAt: stamp(t.StartedAt), Status: string(t.Status), Result: t.Result, Error: t.Error}
}

func toBackgroundTask(m *webv1.BackgroundTask) *host.TaskSnapshot {
	if m == nil {
		return nil
	}
	return &host.TaskSnapshot{TaskID: m.GetTaskId(), Tool: m.GetTool(), StartedAt: toTime(m.GetStartedAt()), Status: core.TaskStatus(m.GetStatus()), Result: m.GetResult(), Error: m.GetError()}
}

func serverStatus(s host.ServerStatus) *webv1.ServerStatus {
	m := &webv1.ServerStatus{ServerId: s.ID, State: s.State.String(), Required: s.Required, CanLogin: s.CanLogin}
	if s.Err != nil {
		m.Error = s.Err.Error()
	}
	return m
}

func toServerStatus(m *webv1.ServerStatus) host.ServerStatus {
	s := host.ServerStatus{MemberStatus: client.MemberStatus{ID: m.GetServerId(), State: connState(m.GetState()), Required: m.GetRequired()}, CanLogin: m.GetCanLogin()}
	if e := m.GetError(); e != "" {
		s.Err = errors.New(e)
	}
	return s
}

// connState reads ConnState.String. A state newer than this build gives one
// whose String is "unknown".
func connState(s string) client.ConnState {
	for c := client.StateDisabled; c <= client.StateNeedsLogin; c++ {
		if c.String() == s {
			return c
		}
	}
	return -1
}
