package wire

import (
	agent "github.com/panyam/chakra"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
)

// runnerEvent returns the message for one event of a turn. An event whose
// kind isn't here gives a message with only the kind.
func runnerEvent(e agent.Event) *webv1.RunnerEvent {
	m := &webv1.RunnerEvent{Kind: string(e.Kind), Step: int32(e.Step), MessageId: e.MessageID}
	call := toolCall(e.ToolCall)
	switch e.Kind {
	case agent.EventTurnBegin:
		m.Event = &webv1.RunnerEvent_TurnBegin{TurnBegin: &webv1.TurnBegin{}}
	case agent.EventThinkingBegin:
		m.Event = &webv1.RunnerEvent_ThinkingBegin{ThinkingBegin: &webv1.ThinkingBegin{}}
	case agent.EventThinkingDelta:
		m.Event = &webv1.RunnerEvent_ThinkingDelta{ThinkingDelta: &webv1.ThinkingDelta{Text: e.Text}}
	case agent.EventThinkingEnd:
		m.Event = &webv1.RunnerEvent_ThinkingEnd{ThinkingEnd: &webv1.ThinkingEnd{}}
	case agent.EventTextDelta:
		m.Event = &webv1.RunnerEvent_TextDelta{TextDelta: &webv1.TextDelta{Text: e.Text}}
	case agent.EventTextWithdrawn:
		m.Event = &webv1.RunnerEvent_TextWithdrawn{TextWithdrawn: &webv1.TextWithdrawn{Reason: e.Reason, Kept: e.Text}}
	case agent.EventToolBegin:
		m.Event = &webv1.RunnerEvent_ToolBegin{ToolBegin: &webv1.ToolBegin{Call: call}}
	case agent.EventToolEnd:
		m.Event = &webv1.RunnerEvent_ToolEnd{ToolEnd: &webv1.ToolEnd{Call: call, Result: toolResult(e.ToolResult)}}
	case agent.EventToolError:
		m.Event = &webv1.RunnerEvent_ToolError{ToolError: &webv1.ToolError{Call: call, Error: e.Error}}
	case agent.EventToolDenied:
		m.Event = &webv1.RunnerEvent_ToolDenied{ToolDenied: &webv1.ToolDenied{Call: call, Reason: e.Reason}}
	case agent.EventToolCancelled:
		m.Event = &webv1.RunnerEvent_ToolCancelled{ToolCancelled: &webv1.ToolCancelled{Call: call, Reason: e.Reason}}
	case agent.EventToolUnavailable:
		m.Event = &webv1.RunnerEvent_ToolUnavailable{ToolUnavailable: &webv1.ToolUnavailable{Call: call, Reason: e.Reason}}
	case agent.EventCompaction:
		c := &webv1.Compaction{}
		if e.Compaction != nil {
			c.Before, c.After = int32(e.Compaction.Before), int32(e.Compaction.After)
		}
		m.Event = &webv1.RunnerEvent_Compaction{Compaction: c}
	case agent.EventSignal:
		s := &webv1.AgentSignal{}
		if e.Signal != nil {
			s = &webv1.AgentSignal{Kind: string(e.Signal.Kind), Name: e.Signal.Name, Note: e.Signal.Note, DataJson: string(e.Signal.Data.Raw()), Source: e.Signal.Source}
		}
		m.Event = &webv1.RunnerEvent_Signal{Signal: s}
	case agent.EventTurnContinued:
		m.Event = &webv1.RunnerEvent_TurnContinued{TurnContinued: &webv1.TurnContinued{Reason: e.Reason}}
	case agent.EventStuck:
		s := &webv1.Stuck{}
		if f := e.Stuck; f != nil {
			s = &webv1.Stuck{Pattern: f.Pattern, Count: int32(f.Count), Window: int32(f.Window), Steps: each(f.Steps, toInt32), Tools: f.Tools, Call: f.Call}
		}
		m.Event = &webv1.RunnerEvent_Stuck{Stuck: s}
	case agent.EventRetrieved:
		r := &webv1.Retrieved{}
		if i := e.Retrieval; i != nil {
			r = &webv1.Retrieved{Block: i.Block, Budget: int32(i.Budget), Tokens: int32(i.Tokens), Injected: each(i.Injected, snippet), Dropped: each(i.Dropped, snippet),
				Failed: each(i.Failed, func(f agent.RetrievalFailure) *webv1.RetrievalFailure {
					return &webv1.RetrievalFailure{Retriever: f.Retriever, Error: f.Error}
				})}
		}
		m.Event = &webv1.RunnerEvent_Retrieved{Retrieved: r}
	case agent.EventRefusalFree:
		m.Event = &webv1.RunnerEvent_RefusalFree{RefusalFree: &webv1.RefusalFree{Reason: e.Reason}}
	case agent.EventPlan:
		p := &webv1.Plan{}
		if e.Plan != nil {
			p = &webv1.Plan{Explanation: e.Plan.Explanation, Steps: each(e.Plan.Steps, func(s agent.PlanStep) *webv1.PlanStep {
				return &webv1.PlanStep{Step: s.Step, Status: s.Status}
			})}
		}
		m.Event = &webv1.RunnerEvent_Plan{Plan: p}
	case agent.EventSlot:
		s := &webv1.SlotUpdate{}
		if e.Slot != nil {
			s.Name, s.Value = e.Slot.Name, e.Slot.Value
		}
		m.Event = &webv1.RunnerEvent_Slot{Slot: s}
	case agent.EventStep:
		m.Event = &webv1.RunnerEvent_StepDone{StepDone: &webv1.StepDone{Model: e.Model, Usage: usage(e.Usage)}}
	case agent.EventTurnEnd:
		m.Event = &webv1.RunnerEvent_TurnEnd{TurnEnd: &webv1.TurnEnd{Result: turnResult(e.Result)}}
	case agent.EventError:
		m.Event = &webv1.RunnerEvent_Error{Error: &webv1.TurnError{Error: e.Error}}
	case agent.EventRecord:
		m.Event = &webv1.RunnerEvent_Record{Record: record(e.Record)}
	}
	return m
}

func toRunnerEvent(m *webv1.RunnerEvent) agent.Event {
	e := agent.Event{Kind: agent.EventKind(m.GetKind()), Step: int(m.GetStep()), MessageID: m.GetMessageId()}
	switch v := m.GetEvent().(type) {
	case *webv1.RunnerEvent_ThinkingDelta:
		e.Text = v.ThinkingDelta.GetText()
	case *webv1.RunnerEvent_TextDelta:
		e.Text = v.TextDelta.GetText()
	case *webv1.RunnerEvent_ToolBegin:
		e.ToolCall = toToolCall(v.ToolBegin.GetCall())
	case *webv1.RunnerEvent_ToolEnd:
		e.ToolCall, e.ToolResult = toToolCall(v.ToolEnd.GetCall()), toToolResult(v.ToolEnd.GetResult())
	case *webv1.RunnerEvent_ToolError:
		e.ToolCall, e.Error = toToolCall(v.ToolError.GetCall()), v.ToolError.GetError()
	case *webv1.RunnerEvent_ToolDenied:
		e.ToolCall, e.Reason = toToolCall(v.ToolDenied.GetCall()), v.ToolDenied.GetReason()
	case *webv1.RunnerEvent_ToolCancelled:
		e.ToolCall, e.Reason = toToolCall(v.ToolCancelled.GetCall()), v.ToolCancelled.GetReason()
	case *webv1.RunnerEvent_ToolUnavailable:
		e.ToolCall, e.Reason = toToolCall(v.ToolUnavailable.GetCall()), v.ToolUnavailable.GetReason()
	case *webv1.RunnerEvent_Compaction:
		e.Compaction = &agent.CompactionInfo{Before: int(v.Compaction.GetBefore()), After: int(v.Compaction.GetAfter())}
	case *webv1.RunnerEvent_Signal:
		s := v.Signal
		e.Signal = &agent.Signal{Kind: agent.SignalKind(s.GetKind()), Name: s.GetName(), Note: s.GetNote(), Data: rawJSON(s.GetDataJson()), Source: s.GetSource()}
	case *webv1.RunnerEvent_TextWithdrawn:
		e.Reason, e.Text = v.TextWithdrawn.GetReason(), v.TextWithdrawn.GetKept()
	case *webv1.RunnerEvent_TurnContinued:
		e.Reason = v.TurnContinued.GetReason()
	case *webv1.RunnerEvent_Stuck:
		s := v.Stuck
		e.Stuck = &agent.StuckFinding{Pattern: s.GetPattern(), Count: int(s.GetCount()), Window: int(s.GetWindow()), Steps: each(s.GetSteps(), toInt), Tools: s.GetTools(), Call: s.GetCall()}
	case *webv1.RunnerEvent_Retrieved:
		r := v.Retrieved
		e.Retrieval = &agent.RetrievalInfo{Block: r.GetBlock(), Budget: int(r.GetBudget()), Tokens: int(r.GetTokens()), Injected: each(r.GetInjected(), toSnippet), Dropped: each(r.GetDropped(), toSnippet),
			Failed: each(r.GetFailed(), func(f *webv1.RetrievalFailure) agent.RetrievalFailure {
				return agent.RetrievalFailure{Retriever: f.GetRetriever(), Error: f.GetError()}
			})}
	case *webv1.RunnerEvent_RefusalFree:
		e.Reason = v.RefusalFree.GetReason()
	case *webv1.RunnerEvent_Plan:
		e.Plan = &agent.Plan{Explanation: v.Plan.GetExplanation(), Steps: each(v.Plan.GetSteps(), func(s *webv1.PlanStep) agent.PlanStep {
			return agent.PlanStep{Step: s.GetStep(), Status: s.GetStatus()}
		})}
	case *webv1.RunnerEvent_Slot:
		e.Slot = &agent.SlotUpdate{Name: v.Slot.GetName(), Value: v.Slot.GetValue()}
	case *webv1.RunnerEvent_StepDone:
		e.Model, e.Usage = v.StepDone.GetModel(), toUsage(v.StepDone.GetUsage())
	case *webv1.RunnerEvent_TurnEnd:
		e.Result = toTurnResult(v.TurnEnd.GetResult())
	case *webv1.RunnerEvent_Error:
		e.Error = v.Error.GetError()
	case *webv1.RunnerEvent_Record:
		e.Record = toRecord(v.Record)
	}
	return e
}

func toInt32(n int) int32 { return int32(n) }
func toInt(n int32) int   { return int(n) }

func snippet(s agent.RetrievedSnippet) *webv1.RetrievedSnippet {
	return &webv1.RetrievedSnippet{Retriever: s.Retriever, Source: s.Source, Score: s.Score, Tokens: int32(s.Tokens)}
}

func toSnippet(m *webv1.RetrievedSnippet) agent.RetrievedSnippet {
	return agent.RetrievedSnippet{Retriever: m.GetRetriever(), Source: m.GetSource(), Score: m.GetScore(), Tokens: int(m.GetTokens())}
}

func record(r *agent.Record) *webv1.AppRecord {
	if r == nil {
		return nil
	}
	return &webv1.AppRecord{Kind: r.Kind, DataJson: string(r.Data.Raw()), TurnId: r.TurnID}
}

func toRecord(m *webv1.AppRecord) *agent.Record {
	if m == nil {
		return nil
	}
	return &agent.Record{Kind: m.GetKind(), Data: rawJSON(m.GetDataJson()), TurnID: m.GetTurnId()}
}

func usage(u *agent.Usage) *webv1.Usage {
	if u == nil {
		return nil
	}
	return &webv1.Usage{InputTokens: int32(u.InputTokens), OutputTokens: int32(u.OutputTokens), CachedInputTokens: int32(u.CachedInputTokens), ReasoningTokens: int32(u.ReasoningTokens)}
}

func toUsage(m *webv1.Usage) *agent.Usage {
	if m == nil {
		return nil
	}
	return &agent.Usage{InputTokens: int(m.GetInputTokens()), OutputTokens: int(m.GetOutputTokens()), CachedInputTokens: int(m.GetCachedInputTokens()), ReasoningTokens: int(m.GetReasoningTokens())}
}

func turnResult(r *agent.TurnResult) *webv1.TurnResult {
	if r == nil {
		return nil
	}
	m := &webv1.TurnResult{
		Text: r.Text, Messages: each(r.Messages, message), Usage: usage(&r.Usage), Steps: int32(r.Steps), FreeRefusals: int32(r.FreeRefusals), FinishReason: r.FinishReason,
		StructuredJson: string(r.Structured.Raw()), StructuredError: r.StructuredError, Unverified: r.Unverified,
		Logprobs: each(r.Logprobs, func(l agent.TokenLogprob) *webv1.TokenLogprob {
			return &webv1.TokenLogprob{Token: l.Token, Logprob: l.Logprob, Top: each(l.Top, func(t agent.TopLogprob) *webv1.TopLogprob {
				return &webv1.TopLogprob{Token: t.Token, Logprob: t.Logprob}
			})}
		}),
	}
	for name, u := range r.UsageByModel {
		if m.UsageByModel == nil {
			m.UsageByModel = map[string]*webv1.Usage{}
		}
		m.UsageByModel[name] = usage(&u)
	}
	return m
}

func toTurnResult(m *webv1.TurnResult) *agent.TurnResult {
	if m == nil {
		return nil
	}
	r := &agent.TurnResult{
		Text: m.GetText(), Messages: each(m.GetMessages(), toMessage), Steps: int(m.GetSteps()), FreeRefusals: int(m.GetFreeRefusals()), FinishReason: m.GetFinishReason(),
		Structured: rawJSON(m.GetStructuredJson()), StructuredError: m.GetStructuredError(), Unverified: m.GetUnverified(),
		Logprobs: each(m.GetLogprobs(), func(l *webv1.TokenLogprob) agent.TokenLogprob {
			return agent.TokenLogprob{Token: l.GetToken(), Logprob: l.GetLogprob(), Top: each(l.GetTop(), func(t *webv1.TopLogprob) agent.TopLogprob {
				return agent.TopLogprob{Token: t.GetToken(), Logprob: t.GetLogprob()}
			})}
		}),
	}
	if u := toUsage(m.GetUsage()); u != nil {
		r.Usage = *u
	}
	for name, u := range m.GetUsageByModel() {
		if r.UsageByModel == nil {
			r.UsageByModel = map[string]agent.Usage{}
		}
		r.UsageByModel[name] = *toUsage(u)
	}
	return r
}

func message(a agent.Message) *webv1.ChatMessage {
	return &webv1.ChatMessage{
		Id: a.ID, Role: string(a.Role), Text: a.Text, ToolCallId: a.ToolCallID, Timestamp: stamp(a.Timestamp), Interrupted: a.Interrupted,
		ToolCalls: each(a.ToolCalls, func(c agent.ToolCall) *webv1.ToolCall { return toolCall(&c) }),
		Parts: each(a.Parts, func(p agent.Part) *webv1.MediaPart {
			return &webv1.MediaPart{Type: p.Type, MimeType: p.MimeType, Data: p.Data}
		}),
	}
}

func toMessage(m *webv1.ChatMessage) agent.Message {
	return agent.Message{
		ID: m.GetId(), Role: agent.Role(m.GetRole()), Text: m.GetText(), ToolCallID: m.GetToolCallId(), Timestamp: toTime(m.GetTimestamp()), Interrupted: m.GetInterrupted(),
		ToolCalls: each(m.GetToolCalls(), func(c *webv1.ToolCall) agent.ToolCall { return *toToolCall(c) }),
		Parts: each(m.GetParts(), func(p *webv1.MediaPart) agent.Part {
			return agent.Part{Type: p.GetType(), MimeType: p.GetMimeType(), Data: p.GetData()}
		}),
	}
}
