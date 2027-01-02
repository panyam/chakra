package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"time"

	wshttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
)

// Audio formats for OpenAIRealtimeConfig.AudioFormat.
const (
	// AudioPCMU is G.711 µ-law at 8 kHz, one byte a sample. Phone lines in
	// North America and Japan use it.
	AudioPCMU = "audio/pcmu"
	// AudioPCMA is G.711 A-law at 8 kHz, for phone lines elsewhere.
	AudioPCMA = "audio/pcma"
	// AudioPCM is 16-bit little-endian mono at 24 kHz.
	AudioPCM = "audio/pcm"
)

// OpenAIRealtimeConfig configures sessions on OpenAI's Realtime API.
type OpenAIRealtimeConfig struct {
	// BaseURL is the API root including the version prefix, such as
	// "https://api.openai.com/v1". The session connects to its "/realtime"
	// over a WebSocket.
	BaseURL string

	// APIKey, when non-empty, is sent as a Bearer token.
	APIKey string

	// Model is the speech-to-speech model, such as "gpt-realtime-2.1".
	Model string

	// Voice is the voice that speaks the replies, such as "marin". Empty
	// leaves it to the server.
	Voice string

	// AudioFormat is the format of the caller's audio and of the replies.
	// Empty means AudioPCM.
	AudioFormat string

	// TranscriptionModel writes down the caller's words. The voice model
	// hears the audio itself and doesn't use them, and a policy gate does.
	// Empty means "gpt-4o-mini-transcribe".
	TranscriptionModel string

	// EndOfSpeech is how long the caller has to be silent before the server
	// answers. People pause in the middle of a message, and a short one makes
	// the model talk over them. A long one delays every reply. Zero leaves it
	// to the server, which uses half a second.
	EndOfSpeech time.Duration
}

// OpenAIRealtime implements agent.Realtime over OpenAI's Realtime API, with no
// SDK (#625). Use it with Runner.RunRealtime.
//
// The server finds where the caller starts and stops speaking, and answers by
// itself. A session lasts at most 60 minutes.
type OpenAIRealtime struct {
	cfg OpenAIRealtimeConfig
	// tap sees every message, for recording one in a test.
	tap func(sent bool, data []byte)
}

// NewOpenAIRealtime validates cfg. BaseURL and Model are required.
func NewOpenAIRealtime(cfg OpenAIRealtimeConfig) (*OpenAIRealtime, error) {
	if cfg.BaseURL == "" || cfg.Model == "" {
		return nil, errors.New("agent: OpenAIRealtimeConfig requires BaseURL and Model")
	}
	cfg.AudioFormat = cmp.Or(cfg.AudioFormat, AudioPCM)
	if !slices.Contains([]string{AudioPCM, AudioPCMU, AudioPCMA}, cfg.AudioFormat) {
		return nil, fmt.Errorf("agent: OpenAIRealtimeConfig.AudioFormat %q is unknown", cfg.AudioFormat)
	}
	cfg.TranscriptionModel = cmp.Or(cfg.TranscriptionModel, "gpt-4o-mini-transcribe")
	return &OpenAIRealtime{cfg: cfg}, nil
}

// Open implements agent.Realtime. It returns once the server has accepted the
// settings, so an unknown model or voice is an error here.
func (o *OpenAIRealtime) Open(ctx context.Context, cfg agent.RealtimeConfig) (agent.RealtimeConn, error) {
	header := http.Header{}
	if o.cfg.APIKey != "" {
		header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}
	ws, err := wshttp.DialWS(ctx, strings.TrimSuffix(o.cfg.BaseURL, "/")+"/realtime?model="+url.QueryEscape(o.cfg.Model), realtimeCodec{tap: o.tap}, &wshttp.DialConfig{Header: header})
	if err != nil {
		return nil, err
	}
	c := &openAIRealtimeConn{ws: ws, names: NewToolNames(cfg.Tools)}
	if err := c.setUp(o.session(cfg, c.names)); err != nil {
		ws.Close()
		return nil, err
	}
	return c, nil
}

func (o *OpenAIRealtime) session(cfg agent.RealtimeConfig, names ToolNames) map[string]any {
	format := map[string]any{"type": o.cfg.AudioFormat}
	if o.cfg.AudioFormat == AudioPCM {
		format["rate"] = 24000
	}
	output := map[string]any{"format": format}
	if o.cfg.Voice != "" {
		output["voice"] = o.cfg.Voice
	}
	turns := map[string]any{"type": "server_vad"}
	if o.cfg.EndOfSpeech > 0 {
		turns["silence_duration_ms"] = o.cfg.EndOfSpeech.Milliseconds()
	}
	tools := make([]map[string]any, len(cfg.Tools))
	for i, td := range cfg.Tools {
		tools[i] = map[string]any{"type": "function", "name": names.Wire(td.Name), "description": td.Description, "parameters": td.InputSchema}
	}
	return map[string]any{
		"type":              "realtime",
		"instructions":      cfg.Instructions,
		"output_modalities": []string{"audio"},
		"tools":             tools,
		"audio": map[string]any{
			"input": map[string]any{
				"format":         format,
				"transcription":  map[string]any{"model": o.cfg.TranscriptionModel},
				"turn_detection": turns,
			},
			"output": output,
		},
	}
}

// realtimeCodec is JSON both ways.
type realtimeCodec struct {
	wshttp.TypedJSONCodec[realtimeMessage, map[string]any]
	tap func(sent bool, data []byte)
}

func (c realtimeCodec) Decode(data []byte, kind wshttp.MessageType) (realtimeMessage, error) {
	if c.tap != nil {
		c.tap(false, data)
	}
	return c.TypedJSONCodec.Decode(data, kind)
}

func (c realtimeCodec) Encode(msg map[string]any) ([]byte, wshttp.MessageType, error) {
	data, kind, err := c.TypedJSONCodec.Encode(msg)
	if c.tap != nil && err == nil {
		c.tap(true, data)
	}
	return data, kind, err
}

// realtimeMessage is what the session uses of a server event.
type realtimeMessage struct {
	Type       string         `json:"type"`
	ItemID     string         `json:"item_id"`
	Transcript string         `json:"transcript"`
	Delta      string         `json:"delta"`
	Error      *realtimeError `json:"error"`
	Response   struct {
		Status        string `json:"status"`
		StatusDetails struct {
			Reason string         `json:"reason"`
			Error  *realtimeError `json:"error"`
		} `json:"status_details"`
		Output []struct {
			Type      string `json:"type"`
			Status    string `json:"status"`
			Name      string `json:"name"`
			CallID    string `json:"call_id"`
			Arguments string `json:"arguments"`
		} `json:"output"`
		Usage *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
			InputDetails struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_token_details"`
		} `json:"usage"`
	} `json:"response"`
}

type realtimeError struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *realtimeError) String() string {
	if e == nil {
		return "no reason given"
	}
	return cmp.Or(e.Message, e.Code, e.Type, "no reason given")
}

type openAIRealtimeConn struct {
	ws    *wshttp.WSClient[realtimeMessage, map[string]any]
	names ToolNames
	// next holds events that one server message made, past the first.
	next []agent.RealtimeEvent

	// speaking is the item whose text came last in this reply.
	speaking string
	// askAgain means the server refused a reply because one was running.
	askAgain bool
}

// setUp sends the settings and waits until the server accepts them.
func (c *openAIRealtimeConn) setUp(session map[string]any) error {
	if err := c.ws.Send(map[string]any{"type": "session.update", "session": session}); err != nil {
		return err
	}
	for {
		m, err := c.ws.Receive()
		if err != nil {
			return err
		}
		switch m.Type {
		case "session.updated":
			return nil
		case "error":
			return fmt.Errorf("the server refused the session: %s", m.Error)
		}
	}
}

func (c *openAIRealtimeConn) AppendAudio(audio []byte) error {
	// JSON writes a []byte as base64, which the server wants.
	return c.ws.Send(map[string]any{"type": "input_audio_buffer.append", "audio": audio})
}

func (c *openAIRealtimeConn) SendToolResults(results []agent.Message) error {
	for _, m := range results {
		if err := c.ws.Send(map[string]any{"type": "conversation.item.create", "item": map[string]any{
			"type": "function_call_output", "call_id": m.ToolCallID, "output": notedText(m.Text, m.Parts),
		}}); err != nil {
			return err
		}
	}
	return nil
}

func (c *openAIRealtimeConn) RequestReply() error {
	return c.ws.Send(map[string]any{"type": "response.create"})
}

func (c *openAIRealtimeConn) Truncate(itemID string, heard time.Duration) error {
	return c.ws.Send(map[string]any{"type": "conversation.item.truncate", "item_id": itemID, "content_index": 0, "audio_end_ms": heard.Milliseconds()})
}

func (c *openAIRealtimeConn) CancelReply() error {
	return c.ws.Send(map[string]any{"type": "response.cancel"})
}

func (c *openAIRealtimeConn) Close() error { return c.ws.Close() }

func (c *openAIRealtimeConn) Recv() (agent.RealtimeEvent, error) {
	for {
		if len(c.next) > 0 {
			ev := c.next[0]
			c.next = c.next[1:]
			return ev, nil
		}
		m, err := c.ws.Receive()
		if err != nil {
			return agent.RealtimeEvent{}, err
		}
		if c.next, err = c.events(m); err != nil {
			return agent.RealtimeEvent{}, err
		}
	}
}

func (c *openAIRealtimeConn) events(m realtimeMessage) ([]agent.RealtimeEvent, error) {
	one := func(ev agent.RealtimeEvent) ([]agent.RealtimeEvent, error) {
		ev.ItemID = m.ItemID
		return []agent.RealtimeEvent{ev}, nil
	}
	switch m.Type {
	case "input_audio_buffer.speech_started":
		return one(agent.RealtimeEvent{Kind: agent.RealtimeSpeechStarted})
	case "input_audio_buffer.speech_stopped":
		return one(agent.RealtimeEvent{Kind: agent.RealtimeSpeechStopped})
	case "conversation.item.input_audio_transcription.completed":
		return one(agent.RealtimeEvent{Kind: agent.RealtimeHeard, Text: strings.TrimSpace(m.Transcript)})
	case "conversation.item.input_audio_transcription.failed":
		return one(agent.RealtimeEvent{Kind: agent.RealtimeHeard, Error: m.Error.String()})
	case "response.created":
		// This reply began after the refused one was asked for, so it has
		// read everything that one would have.
		c.askAgain, c.speaking = false, ""
		return one(agent.RealtimeEvent{Kind: agent.RealtimeReplyStarted})
	case "response.output_audio.delta":
		var audio []byte
		if err := json.Unmarshal([]byte(`"`+m.Delta+`"`), &audio); err != nil {
			return nil, fmt.Errorf("the reply's audio: %w", err)
		}
		return one(agent.RealtimeEvent{Kind: agent.RealtimeReplyAudio, Audio: audio})
	case "response.output_audio_transcript.delta":
		text := m.Delta
		if c.speaking != "" && c.speaking != m.ItemID {
			// One reply can have two messages.
			text = "\n\n" + text
		}
		c.speaking = m.ItemID
		return one(agent.RealtimeEvent{Kind: agent.RealtimeReplyText, Text: text})
	case "response.done":
		evs := c.replyDone(m)
		if c.askAgain {
			c.askAgain = false
			if err := c.RequestReply(); err != nil {
				return nil, err
			}
		}
		return evs, nil
	case "error":
		if m.Error != nil && m.Error.Code == "conversation_already_has_active_response" {
			c.askAgain = true
			return nil, nil
		}
		if m.Error != nil && m.Error.Code == "response_cancel_not_active" {
			// The reply ended just before the cancel got there.
			return nil, nil
		}
		return one(agent.RealtimeEvent{Kind: agent.RealtimeWarning, Error: m.Error.String()})
	}
	return nil, nil
}

func (c *openAIRealtimeConn) replyDone(m realtimeMessage) []agent.RealtimeEvent {
	r := m.Response
	done := agent.RealtimeEvent{Kind: agent.RealtimeReplyDone}
	if u := r.Usage; u != nil {
		done.Usage = &agent.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedInputTokens: u.InputDetails.Cached}
	}
	var evs []agent.RealtimeEvent
	switch r.Status {
	case "cancelled":
		done.Cancelled = true
		return []agent.RealtimeEvent{done}
	case "failed":
		done.Error = r.StatusDetails.Error.String()
		return []agent.RealtimeEvent{done}
	case "incomplete":
		evs = append(evs, agent.RealtimeEvent{Kind: agent.RealtimeWarning, Error: "the reply is incomplete: " + cmp.Or(r.StatusDetails.Reason, "no reason given")})
	}
	for _, it := range r.Output {
		// An incomplete call has only part of its arguments.
		if it.Type == "function_call" && it.Status != "incomplete" {
			done.ToolCalls = append(done.ToolCalls, agent.ToolCall{ID: it.CallID, Name: c.names.Real(it.Name), Args: agent.ToolCallArgsFromJSON(json.RawMessage(cmp.Or(it.Arguments, "{}")))})
		}
	}
	return append(evs, done)
}
