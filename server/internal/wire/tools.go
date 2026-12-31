package wire

import (
	"encoding/json"
	"time"

	agent "github.com/panyam/chakra"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ToolResultToProto returns the message for a tool's result.
func ToolResultToProto(r core.ToolResult) *webv1.ToolResult {
	m := toolResult(&r)
	fixUTF8(m.ProtoReflect())
	return m
}

// ToolResultFromProto returns the tool result a message stands for.
func ToolResultFromProto(m *webv1.ToolResult) core.ToolResult {
	if r := toToolResult(m); r != nil {
		return *r
	}
	return core.ToolResult{}
}

func each[T, U any](in []T, f func(T) U) []U {
	if len(in) == 0 {
		return nil
	}
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

func toolCall(c *agent.ToolCall) *webv1.ToolCall {
	if c == nil {
		return nil
	}
	return &webv1.ToolCall{Id: c.ID, Name: c.Name, ArgsJson: string(c.Args.Raw())}
}

func toToolCall(m *webv1.ToolCall) *agent.ToolCall {
	if m == nil {
		return nil
	}
	return &agent.ToolCall{ID: m.GetId(), Name: m.GetName(), Args: rawJSON(m.GetArgsJson())}
}

func toolResult(r *core.ToolResult) *webv1.ToolResult {
	if r == nil {
		return nil
	}
	m := &webv1.ToolResult{
		Content:           each(r.Content, content),
		IsError:           r.IsError,
		StructuredContent: value(r.StructuredContent),
		ResultType:        string(r.ResultType),
	}
	if r.Meta != nil {
		m.Meta = object(r.Meta)
	}
	return m
}

func toToolResult(m *webv1.ToolResult) *core.ToolResult {
	if m == nil {
		return nil
	}
	return &core.ToolResult{
		Content:           each(m.GetContent(), toContent),
		IsError:           m.GetIsError(),
		StructuredContent: toAny(m.GetStructuredContent()),
		ResultType:        core.ResultType(m.GetResultType()),
		Meta:              fromObject[core.ToolResultMeta](m.GetMeta()),
	}
}

func content(c core.Content) *webv1.Content {
	data, stored := blob(c.Data)
	m := &webv1.Content{
		Type: c.Type, Text: c.Text, MimeType: c.MimeType, Data: data, Stored: stored, Uri: c.URI, Name: c.Name, Title: c.Title,
		Description: c.Description, Size: c.Size, Icons: each(c.Icons, icon), Annotations: mapObject(c.Annotations), Meta: mapObject(c.Meta),
	}
	if r := c.Resource; r != nil {
		data, stored := blob(r.Blob)
		m.Resource = &webv1.ResourceContent{Uri: r.URI, MimeType: r.MimeType, Text: r.Text, Blob: data, Stored: stored}
	}
	return m
}

func toContent(m *webv1.Content) core.Content {
	c := core.Content{
		Type: m.GetType(), Text: m.GetText(), MimeType: m.GetMimeType(), Data: toBlob(m.GetData(), m.GetStored()), URI: m.GetUri(), Name: m.GetName(), Title: m.GetTitle(),
		Description: m.GetDescription(), Size: m.Size, Icons: each(m.GetIcons(), toIcon), Annotations: toMap(m.GetAnnotations()), Meta: toMap(m.GetMeta()),
	}
	if r := m.GetResource(); r != nil {
		c.Resource = &core.ResourceContent{URI: r.GetUri(), MimeType: r.GetMimeType(), Text: r.GetText(), Blob: toBlob(r.GetBlob(), r.GetStored())}
	}
	return c
}

// blob splits a data field into base64 and a reference to one of the session's
// files. One of them is empty.
func blob(data string) (string, *webv1.Blob) {
	hash, size, ok := agent.ParseBlobData(data)
	if !ok {
		return data, nil
	}
	return "", &webv1.Blob{Hash: hash, Size: size}
}

func toBlob(data string, m *webv1.Blob) string {
	if m == nil {
		return data
	}
	return agent.BlobData(m.GetHash(), m.GetSize())
}

func icon(i core.Icon) *webv1.Icon {
	return &webv1.Icon{Src: i.Src, MimeType: i.MIMEType, Sizes: i.Sizes, Theme: i.Theme}
}

func toIcon(m *webv1.Icon) core.Icon {
	return core.Icon{Src: m.GetSrc(), MIMEType: m.GetMimeType(), Sizes: m.GetSizes(), Theme: m.GetTheme()}
}

func toolDef(d core.ToolDef) *webv1.ToolDef {
	m := &webv1.ToolDef{
		Name: d.Name, Title: d.Title, Description: d.Description, InputSchemaJson: document(d.InputSchema), OutputSchemaJson: document(d.OutputSchema),
		Annotations: mapObject(d.Annotations), Icons: each(d.Icons, icon),
	}
	if d.Meta != nil {
		m.Meta = object(d.Meta)
	}
	if d.Execution != nil {
		m.TaskSupport = string(d.Execution.TaskSupport)
	}
	return m
}

func toToolDef(m *webv1.ToolDef) core.ToolDef {
	d := core.ToolDef{
		Name: m.GetName(), Title: m.GetTitle(), Description: m.GetDescription(), InputSchema: fromDocument(m.GetInputSchemaJson()),
		OutputSchema: fromDocument(m.GetOutputSchemaJson()), Annotations: toMap(m.GetAnnotations()), Icons: each(m.GetIcons(), toIcon),
		Meta: fromObject[core.ToolMeta](m.GetMeta()),
	}
	if s := m.GetTaskSupport(); s != "" {
		d.Execution = &core.ToolExecution{TaskSupport: core.TaskSupport(s)}
	}
	return d
}

func elicitation(r *core.ElicitationRequest) *webv1.Elicitation {
	if r == nil {
		return nil
	}
	m := &webv1.Elicitation{Message: r.Message, RequestedSchemaJson: string(r.RequestedSchema), Mode: r.Mode, Url: r.URL, ElicitationId: r.ElicitationID}
	if r.Meta != nil {
		m.Meta = object(r.Meta)
	}
	return m
}

func toElicitation(m *webv1.Elicitation) *core.ElicitationRequest {
	if m == nil {
		return nil
	}
	return &core.ElicitationRequest{
		Message: m.GetMessage(), RequestedSchema: rawMessage(m.GetRequestedSchemaJson()), Mode: m.GetMode(), URL: m.GetUrl(),
		ElicitationID: m.GetElicitationId(), Meta: fromObject[core.ElicitationMeta](m.GetMeta()),
	}
}

func mcpTask(t *core.DetailedTask) *webv1.McpTask {
	if t == nil {
		return nil
	}
	m := &webv1.McpTask{
		TaskId: t.TaskID, Status: string(t.Status), StatusMessage: t.StatusMessage, CreatedAt: t.CreatedAt, LastUpdatedAt: t.LastUpdatedAt,
		TtlMs: number[int64](t.TTLMs), PollIntervalMs: number[int64](t.PollIntervalMs), Result: toolResult(t.Result), ResultType: string(t.ResultType), Extras: mapObject(t.Extras),
	}
	if e := t.Error; e != nil {
		m.Error = &webv1.McpTaskError{Code: int32(e.Code), Message: e.Message, Data: value(e.Data)}
	}
	for k, r := range t.InputRequests {
		if m.InputRequests == nil {
			m.InputRequests = map[string]*webv1.InputRequest{}
		}
		m.InputRequests[k] = &webv1.InputRequest{Method: r.Method, ParamsJson: string(r.Params)}
	}
	return m
}

func toMCPTask(m *webv1.McpTask) *core.DetailedTask {
	if m == nil {
		return nil
	}
	t := &core.DetailedTask{
		ResultType: core.ResultType(m.GetResultType()),
		TaskInfoV2: core.TaskInfoV2{
			TaskID: m.GetTaskId(), Status: core.TaskStatus(m.GetStatus()), StatusMessage: m.GetStatusMessage(), CreatedAt: m.GetCreatedAt(),
			LastUpdatedAt: m.GetLastUpdatedAt(), TTLMs: number[int](m.TtlMs), PollIntervalMs: number[int](m.PollIntervalMs),
		},
		Result: toToolResult(m.GetResult()),
		Extras: toMap(m.GetExtras()),
	}
	if e := m.GetError(); e != nil {
		t.Error = &core.TaskError{Code: int(e.GetCode()), Message: e.GetMessage(), Data: toAny(e.GetData())}
	}
	for k, r := range m.GetInputRequests() {
		if t.InputRequests == nil {
			t.InputRequests = core.InputRequests{}
		}
		t.InputRequests[k] = core.InputRequest{Method: r.GetMethod(), Params: rawMessage(r.GetParamsJson())}
	}
	return t
}

func number[T, F int | int64](p *F) *T {
	if p == nil {
		return nil
	}
	n := T(*p)
	return &n
}

func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func toTime(m *timestamppb.Timestamp) time.Time {
	if m == nil {
		return time.Time{}
	}
	return m.AsTime()
}

func rawJSON(s string) core.RawJSON {
	if s == "" {
		return core.RawJSON{}
	}
	return core.NewRawJSON(json.RawMessage(s))
}

func rawMessage(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}

// document is v as a JSON document. A v that JSON can't hold, such as one
// with a func in it, gives an empty one.
func document(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func fromDocument(s string) any {
	var v any
	if s == "" || json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return v
}

// value is v as a JSON value, and nil for a v that JSON can't hold.
func value(v any) *structpb.Value {
	s := document(v)
	if s == "" {
		return nil
	}
	m := &structpb.Value{}
	if m.UnmarshalJSON([]byte(s)) != nil {
		return nil
	}
	return m
}

func toAny(m *structpb.Value) any {
	if m == nil {
		return nil
	}
	return m.AsInterface()
}

// object is v, which JSON writes as an object, as a Struct.
func object(v any) *structpb.Struct { return value(v).GetStructValue() }

func mapObject(m map[string]any) *structpb.Struct {
	if len(m) == 0 {
		return nil
	}
	return object(m)
}

func toMap(m *structpb.Struct) map[string]any {
	if m == nil {
		return nil
	}
	return m.AsMap()
}

// fromObject reads a T from the object it was written as.
func fromObject[T any](m *structpb.Struct) *T {
	if m == nil {
		return nil
	}
	v := new(T)
	b, err := m.MarshalJSON()
	if err != nil || json.Unmarshal(b, v) != nil {
		return nil
	}
	return v
}
