// Package wire converts between the Go types a session's events and command
// results have in process and their messages in chakra.web.v1. The server
// writes the messages and hostclient reads them back.
//
// The conversion loses nothing. An event a client reads equals the one the
// host emitted, apart from what JSON can't hold either: an error's type, a
// time's zone, and nil against empty. The tests fill every field of the Go
// types, so a new field that has no place in the proto fails them (A2).
package wire

import (
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// steerLabel is HostEvent.Label on a user input that joined a running turn.
const steerLabel = "steer"

// EventToProto returns the frame for an event. An event whose kind isn't here
// gives a frame with the kind and no event.
func EventToProto(ev host.HostEvent) *webv1.Frame {
	f := &webv1.Frame{Kind: string(ev.Kind), RunId: ev.RunID, Cursor: ev.Cursor, TurnStart: ev.TurnStart, ToolSource: ev.ToolSource}
	switch ev.Kind {
	case host.HostRunnerEvent:
		f.Event = &webv1.Frame_RunnerEvent{RunnerEvent: runnerEvent(ev.RunnerEvent)}
	case host.HostSubAgentEvent:
		f.Event = &webv1.Frame_SubAgentEvent{SubAgentEvent: &webv1.SubAgentEvent{Scope: ev.SubAgent.Scope, Depth: int32(ev.SubAgent.Depth), Event: runnerEvent(ev.SubAgent.Event)}}
	case host.HostUserInput:
		f.Event = &webv1.Frame_UserInput{UserInput: &webv1.UserInput{TurnId: ev.TurnID, Text: ev.Message, Steer: ev.Label == steerLabel, ClientMessageId: ev.ClientMessageID, By: ev.By}}
	case host.HostTurnDone:
		f.Event = &webv1.Frame_TurnDone{TurnDone: &webv1.TurnDone{TurnId: ev.TurnID, Result: turnResult(ev.Result)}}
	case host.HostTurnFailed:
		f.Event = &webv1.Frame_TurnFailed{TurnFailed: &webv1.TurnFailed{TurnId: ev.TurnID, Error: ev.Err}}
	case host.HostTurnCancelled:
		f.Event = &webv1.Frame_TurnCancelled{TurnCancelled: &webv1.TurnCancelled{TurnId: ev.TurnID, Reason: ev.Err}}
	case host.HostCommandResult:
		f.Event = &webv1.Frame_CommandResult{CommandResult: command(ev.Command)}
	case host.HostSessionChanged:
		f.Event = &webv1.Frame_SessionChanged{SessionChanged: &webv1.SessionChanged{}}
	case host.HostSessionWarn:
		f.Event = &webv1.Frame_SessionWarn{SessionWarn: &webv1.SessionWarn{Error: ev.Err}}
	case host.HostTriggerFired:
		f.Event = &webv1.Frame_TriggerFired{TriggerFired: &webv1.TriggerFired{TurnId: ev.TurnID, Label: ev.Label}}
	case host.HostMessage:
		f.Event = &webv1.Frame_Message{Message: &webv1.Notice{Text: ev.Message}}
	case host.HostElicitRequest:
		f.Event = &webv1.Frame_ElicitRequest{ElicitRequest: &webv1.ElicitRequest{AskId: ev.AskID, Request: elicitation(ev.Elicit)}}
	case host.HostElicitResolved:
		f.Event = &webv1.Frame_ElicitResolved{ElicitResolved: &webv1.ElicitResolved{AskId: ev.AskID, By: ev.By, Action: AskActionToProto(ev.Action), Question: ev.Message, Approval: ev.Approval}}
	case host.HostSkillsLoaded:
		f.Event = &webv1.Frame_SkillsLoaded{SkillsLoaded: &webv1.SkillsLoaded{ServerId: ev.ServerID, Loaded: int32(ev.Loaded), Skipped: int32(ev.Skipped)}}
	case host.HostSkillSkipped:
		f.Event = &webv1.Frame_SkillSkipped{SkillSkipped: &webv1.SkillSkipped{ServerId: ev.ServerID, Uri: ev.URI, Error: ev.Err}}
	case host.HostEventDropped:
		f.Event = &webv1.Frame_EventDropped{EventDropped: &webv1.EventDropped{ServerId: ev.ServerID, EventName: ev.EventName}}
	case host.HostTaskStatus:
		f.Event = &webv1.Frame_TaskStatus{TaskStatus: &webv1.TaskStatusChanged{Task: mcpTask(ev.TaskStatus)}}
	case host.HostTaskDetached:
		f.Event = &webv1.Frame_TaskDetached{TaskDetached: &webv1.TaskDetached{Task: backgroundTask(ev.Task)}}
	case host.HostTaskCompleted:
		f.Event = &webv1.Frame_TaskCompleted{TaskCompleted: &webv1.TaskCompleted{Task: backgroundTask(ev.Task)}}
	case host.HostServerStateChanged:
		f.Event = &webv1.Frame_ServerStateChanged{ServerStateChanged: &webv1.ServerStateChanged{ServerId: ev.ServerID, State: ev.ServerState, Error: ev.Err}}
	case host.HostHandoff:
		f.Event = &webv1.Frame_Handoff{Handoff: &webv1.Handoff{From: ev.From, To: ev.To}}
	case host.HostProcessOutput:
		o := &webv1.ProcessOutput{}
		if p := ev.ProcessOutput; p != nil {
			o = &webv1.ProcessOutput{
				Source: p.Source, ProcessId: p.ID, Command: p.Command, Text: p.Text, Tty: p.TTY, Cols: int32(p.Cols), Rows: int32(p.Rows),
				Dropped: p.Dropped, Paused: p.Paused, Exited: p.Exited, ExitCode: int32(p.ExitCode),
			}
		}
		f.Event = &webv1.Frame_ProcessOutput{ProcessOutput: o}
	case host.HostRecord:
		f.Event = &webv1.Frame_Record{Record: record(ev.Record)}
	case host.HostSessionMessage:
		f.Event = &webv1.Frame_SessionMessage{SessionMessage: sessionMessage(ev.SessionMessage)}
	case host.HostSessionUpdated:
		u := &webv1.SessionUpdated{Text: ev.Message, By: ev.By, ClientMessageId: ev.ClientMessageID}
		if s := ev.Settings; s != nil {
			u.ModelLabel, u.ActiveProvider, u.ApprovalMode = s.ModelLabel, s.ActiveProvider, s.ApprovalMode
		}
		f.Event = &webv1.Frame_SessionUpdated{SessionUpdated: u}
	}
	fixUTF8(f.ProtoReflect())
	return f
}

// askActions are MCP's names for the actions.
var askActions = map[string]webv1.AskAction{
	"accept":  webv1.AskAction_ASK_ACTION_ACCEPT,
	"decline": webv1.AskAction_ASK_ACTION_DECLINE,
	"cancel":  webv1.AskAction_ASK_ACTION_CANCEL,
}

// AskActionToProto returns the action for one of MCP's names, and the
// unspecified action for any other string.
func AskActionToProto(name string) webv1.AskAction { return askActions[name] }

// AskActionFromProto returns MCP's name for an action, and "" for one that
// isn't an answer.
func AskActionFromProto(a webv1.AskAction) string {
	for name, v := range askActions {
		if v == a {
			return name
		}
	}
	return ""
}

func sessionMessage(m *host.SessionMessage) *webv1.SessionMessage {
	if m == nil {
		return nil
	}
	return &webv1.SessionMessage{
		Id: m.ID, From: &webv1.SessionRef{SessionId: m.From.ID, Title: m.From.Title, Product: m.From.Product},
		Text: m.Text, Event: m.Event, DataJson: string(m.Data.Raw()), Time: stamp(m.Time), Handled: m.Handled,
	}
}

func toSessionMessage(m *webv1.SessionMessage) *host.SessionMessage {
	if m == nil {
		return nil
	}
	return &host.SessionMessage{
		ID: m.GetId(), From: host.SessionRef{ID: m.GetFrom().GetSessionId(), Title: m.GetFrom().GetTitle(), Product: m.GetFrom().GetProduct()},
		Text: m.GetText(), Event: m.GetEvent(), Data: rawJSON(m.GetDataJson()), Time: toTime(m.GetTime()), Handled: m.GetHandled(),
	}
}

// EventFromProto returns the event a frame stands for. A frame from a newer
// server, whose event this build doesn't know, gives one with its kind and
// cursor.
func EventFromProto(f *webv1.Frame) host.HostEvent {
	ev := host.HostEvent{Kind: host.HostEventKind(f.GetKind()), RunID: f.GetRunId(), Cursor: f.GetCursor(), TurnStart: f.GetTurnStart(), ToolSource: f.GetToolSource()}
	switch v := f.GetEvent().(type) {
	case *webv1.Frame_RunnerEvent:
		ev.RunnerEvent = toRunnerEvent(v.RunnerEvent)
	case *webv1.Frame_SubAgentEvent:
		ev.SubAgent = agent.SubAgentEvent{Scope: v.SubAgentEvent.GetScope(), Depth: int(v.SubAgentEvent.GetDepth()), Event: toRunnerEvent(v.SubAgentEvent.GetEvent())}
	case *webv1.Frame_UserInput:
		ev.TurnID, ev.Message = v.UserInput.GetTurnId(), v.UserInput.GetText()
		ev.ClientMessageID, ev.By = v.UserInput.GetClientMessageId(), v.UserInput.GetBy()
		if v.UserInput.GetSteer() {
			ev.Label = steerLabel
		}
	case *webv1.Frame_TurnDone:
		ev.TurnID, ev.Result = v.TurnDone.GetTurnId(), toTurnResult(v.TurnDone.GetResult())
	case *webv1.Frame_TurnFailed:
		ev.TurnID, ev.Err = v.TurnFailed.GetTurnId(), v.TurnFailed.GetError()
	case *webv1.Frame_TurnCancelled:
		ev.TurnID, ev.Err = v.TurnCancelled.GetTurnId(), v.TurnCancelled.GetReason()
	case *webv1.Frame_CommandResult:
		ev.Command = CommandFromProto(v.CommandResult)
	case *webv1.Frame_SessionWarn:
		ev.Err = v.SessionWarn.GetError()
	case *webv1.Frame_TriggerFired:
		ev.TurnID, ev.Label = v.TriggerFired.GetTurnId(), v.TriggerFired.GetLabel()
	case *webv1.Frame_Message:
		ev.Message = v.Message.GetText()
	case *webv1.Frame_ElicitRequest:
		ev.AskID, ev.Elicit = v.ElicitRequest.GetAskId(), toElicitation(v.ElicitRequest.GetRequest())
	case *webv1.Frame_ElicitResolved:
		ev.AskID, ev.By = v.ElicitResolved.GetAskId(), v.ElicitResolved.GetBy()
		ev.Action, ev.Message = AskActionFromProto(v.ElicitResolved.GetAction()), v.ElicitResolved.GetQuestion()
		ev.Approval = v.ElicitResolved.GetApproval()
	case *webv1.Frame_SkillsLoaded:
		ev.ServerID, ev.Loaded, ev.Skipped = v.SkillsLoaded.GetServerId(), int(v.SkillsLoaded.GetLoaded()), int(v.SkillsLoaded.GetSkipped())
	case *webv1.Frame_SkillSkipped:
		ev.ServerID, ev.URI, ev.Err = v.SkillSkipped.GetServerId(), v.SkillSkipped.GetUri(), v.SkillSkipped.GetError()
	case *webv1.Frame_EventDropped:
		ev.ServerID, ev.EventName = v.EventDropped.GetServerId(), v.EventDropped.GetEventName()
	case *webv1.Frame_TaskStatus:
		ev.TaskStatus = toMCPTask(v.TaskStatus.GetTask())
	case *webv1.Frame_TaskDetached:
		ev.Task = toBackgroundTask(v.TaskDetached.GetTask())
	case *webv1.Frame_TaskCompleted:
		ev.Task = toBackgroundTask(v.TaskCompleted.GetTask())
	case *webv1.Frame_ServerStateChanged:
		ev.ServerID, ev.ServerState, ev.Err = v.ServerStateChanged.GetServerId(), v.ServerStateChanged.GetState(), v.ServerStateChanged.GetError()
	case *webv1.Frame_Handoff:
		ev.From, ev.To = v.Handoff.GetFrom(), v.Handoff.GetTo()
	case *webv1.Frame_ProcessOutput:
		p := v.ProcessOutput
		ev.ProcessOutput = &host.ProcessOutput{
			Source: p.GetSource(), ID: p.GetProcessId(), Command: p.GetCommand(), Text: p.GetText(), TTY: p.GetTty(), Cols: int(p.GetCols()), Rows: int(p.GetRows()),
			Dropped: p.GetDropped(), Paused: p.GetPaused(), Exited: p.GetExited(), ExitCode: int(p.GetExitCode()),
		}
	case *webv1.Frame_Record:
		ev.Record, ev.TurnID = toRecord(v.Record), v.Record.GetTurnId()
	case *webv1.Frame_SessionMessage:
		ev.SessionMessage = toSessionMessage(v.SessionMessage)
	case *webv1.Frame_SessionUpdated:
		u := v.SessionUpdated
		ev.Message, ev.By, ev.ClientMessageID = u.GetText(), u.GetBy(), u.GetClientMessageId()
		ev.Settings = &host.SessionSettings{ModelLabel: u.GetModelLabel(), ActiveProvider: u.GetActiveProvider(), ApprovalMode: u.GetApprovalMode()}
	}
	return ev
}

// fixUTF8 replaces the bytes of m's strings that are not UTF-8, much as
// encoding/json does. Protobuf refuses to send such a string, and one byte of
// a process's output would then end the stream.
func fixUTF8(m protoreflect.Message) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			fixMap(fd, v.Map())
		case fd.IsList():
			l := v.List()
			for i := range l.Len() {
				if s, ok := fixValue(fd, l.Get(i)); ok {
					l.Set(i, s)
				}
			}
		default:
			if s, ok := fixValue(fd, v); ok {
				m.Set(fd, s)
			}
		}
		return true
	})
}

func fixMap(fd protoreflect.FieldDescriptor, m protoreflect.Map) {
	type entry struct {
		old, key protoreflect.MapKey
		val      protoreflect.Value
	}
	var changed []entry
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		key, keyOK := fixValue(fd.MapKey(), k.Value())
		val, valOK := fixValue(fd.MapValue(), v)
		if keyOK || valOK {
			e := entry{old: k, key: k, val: v}
			if keyOK {
				e.key = key.MapKey()
			}
			if valOK {
				e.val = val
			}
			changed = append(changed, e)
		}
		return true
	})
	for _, e := range changed {
		m.Clear(e.old)
		m.Set(e.key, e.val)
	}
}

// fixValue returns the repaired string and true when v needed it. It repairs a
// message in place.
func fixValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) (protoreflect.Value, bool) {
	switch fd.Kind() {
	case protoreflect.MessageKind:
		fixUTF8(v.Message())
	case protoreflect.StringKind:
		if s := strings.ToValidUTF8(v.String(), "\uFFFD"); s != v.String() {
			return protoreflect.ValueOfString(s), true
		}
	}
	return v, false
}
