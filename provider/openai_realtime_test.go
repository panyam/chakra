package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	wshttp "github.com/panyam/servicekit/http"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// wsLine is one message of a recorded session.
type wsLine struct {
	// Sent is a message from us. The rest are the server's.
	Sent bool           `json:"sent,omitempty"`
	Msg  map[string]any `json:"msg"`
}

// playServer plays the server's side of lines. At each message of ours it
// waits for the client to send the same one, leaving out its audio. It closes
// the connection normally at the end.
func playServer(t *testing.T, lines []wsLine) *OpenAIRealtime {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != "gpt-realtime-2.1" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("connected to %s with %q", r.URL, r.Header.Get("Authorization"))
		}
		up := wshttp.DefaultWSConnConfig().Upgrader
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		next := func() (map[string]any, error) {
			for {
				var m map[string]any
				_, data, err := conn.ReadMessage()
				if err == nil {
					err = json.Unmarshal(data, &m)
				}
				if err != nil || m["type"] != "input_audio_buffer.append" {
					return m, err
				}
			}
		}
		for i, l := range lines {
			if !l.Sent {
				data, err := json.Marshal(l.Msg)
				if err == nil {
					err = conn.WriteMessage(wshttp.TextMessage, data)
				}
				if err != nil {
					t.Errorf("message %d: %v", i, err)
					return
				}
				continue
			}
			got, err := next()
			if err != nil {
				t.Errorf("waiting for message %d, %s: %v", i, l.Msg["type"], err)
				return
			}
			if want := canon(l.Msg); !reflect.DeepEqual(canon(got), want) {
				t.Errorf("message %d:\n got %v\nwant %v", i, canon(got), want)
			}
		}
		// The client reads what was sent before the close.
		_ = conn.WriteClose(wshttp.CloseCodeNormal, "", time.Now().Add(time.Second))
		_, _ = next()
	}))
	t.Cleanup(srv.Close)
	o, err := NewOpenAIRealtime(OpenAIRealtimeConfig{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "gpt-realtime-2.1", Voice: "marin", AudioFormat: AudioPCMU, EndOfSpeech: 900 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// canon is m as JSON has it, without the one value that depends on the clock.
func canon(m map[string]any) map[string]any {
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if _, ok := out["audio_end_ms"]; ok {
		out["audio_end_ms"] = "some"
	}
	return out
}

func server(typ string, kv ...any) wsLine {
	m := map[string]any{"type": typ}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return wsLine{Msg: m}
}

func client(typ string, kv ...any) wsLine {
	l := server(typ, kv...)
	l.Sent = true
	return l
}

// opened is the handshake of a session with no instructions or tools.
func opened(rest ...wsLine) []wsLine {
	pcmu := map[string]any{"type": "audio/pcmu"}
	return append([]wsLine{
		server("session.created"),
		client("session.update", "session", map[string]any{
			"type": "realtime", "instructions": "", "output_modalities": []string{"audio"}, "tools": []any{},
			"audio": map[string]any{
				"input":  map[string]any{"format": pcmu, "transcription": map[string]any{"model": "gpt-4o-mini-transcribe"}, "turn_detection": map[string]any{"type": "server_vad", "silence_duration_ms": 900}},
				"output": map[string]any{"format": pcmu, "voice": "marin"},
			},
		}),
		server("session.updated"),
	}, rest...)
}

// recvAll reads a session to its end.
func recvAll(t *testing.T, c agent.RealtimeConn) []agent.RealtimeEvent {
	t.Helper()
	var evs []agent.RealtimeEvent
	for {
		ev, err := c.Recv()
		if err == io.EOF {
			return evs
		}
		if err != nil {
			t.Fatal(err)
		}
		evs = append(evs, ev)
	}
}

func TestOpenAIRealtimeEvents(t *testing.T) {
	done := func(response map[string]any) wsLine { return server("response.done", "response", response) }
	call := func(status string) map[string]any {
		return map[string]any{"type": "function_call", "status": status, "name": "refund", "call_id": "c1", "arguments": ""}
	}
	reason := map[string]any{"message": "over quota"}
	for name, c := range map[string]struct {
		msg  wsLine
		want []agent.RealtimeEvent
	}{
		"speech starts":    {server("input_audio_buffer.speech_started", "item_id", "i"), []agent.RealtimeEvent{{Kind: agent.RealtimeSpeechStarted, ItemID: "i"}}},
		"speech stops":     {server("input_audio_buffer.speech_stopped", "item_id", "i"), []agent.RealtimeEvent{{Kind: agent.RealtimeSpeechStopped, ItemID: "i"}}},
		"words":            {server("conversation.item.input_audio_transcription.completed", "item_id", "i", "transcript", "yes\n"), []agent.RealtimeEvent{{Kind: agent.RealtimeHeard, ItemID: "i", Text: "yes"}}},
		"no words":         {server("conversation.item.input_audio_transcription.failed", "item_id", "i", "error", reason), []agent.RealtimeEvent{{Kind: agent.RealtimeHeard, ItemID: "i", Error: "over quota"}}},
		"audio":            {server("response.output_audio.delta", "item_id", "i", "delta", "AQI="), []agent.RealtimeEvent{{Kind: agent.RealtimeReplyAudio, ItemID: "i", Audio: []byte{1, 2}}}},
		"text":             {server("response.output_audio_transcript.delta", "item_id", "i", "delta", " ok"), []agent.RealtimeEvent{{Kind: agent.RealtimeReplyText, ItemID: "i", Text: " ok"}}},
		"a warning":        {server("error", "error", reason), []agent.RealtimeEvent{{Kind: agent.RealtimeWarning, Error: "over quota"}}},
		"something new":    {server("response.sparkles"), nil},
		"cancelled":        {done(map[string]any{"status": "cancelled", "output": []any{call("completed")}}), []agent.RealtimeEvent{{Kind: agent.RealtimeReplyDone, Cancelled: true}}},
		"failed":           {done(map[string]any{"status": "failed", "status_details": map[string]any{"error": reason}}), []agent.RealtimeEvent{{Kind: agent.RealtimeReplyDone, Error: "over quota"}}},
		"failed, no cause": {done(map[string]any{"status": "failed"}), []agent.RealtimeEvent{{Kind: agent.RealtimeReplyDone, Error: "no reason given"}}},
		"half a call": {done(map[string]any{"status": "incomplete", "status_details": map[string]any{"reason": "max_output_tokens"}, "output": []any{call("incomplete")}}),
			[]agent.RealtimeEvent{{Kind: agent.RealtimeWarning, Error: "the reply is incomplete: max_output_tokens"}, {Kind: agent.RealtimeReplyDone}}},
		"a call and its cost": {done(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message"}, call("completed")}, "usage": map[string]any{"input_tokens": 9, "output_tokens": 2, "input_token_details": map[string]any{"cached_tokens": 5}}}),
			[]agent.RealtimeEvent{{Kind: agent.RealtimeReplyDone, Usage: &agent.Usage{InputTokens: 9, OutputTokens: 2, CachedInputTokens: 5}, ToolCalls: []agent.ToolCall{{ID: "c1", Name: "refund", Args: core.NewRawJSON([]byte("{}"))}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := playServer(t, opened(c.msg)).Open(t.Context(), agent.RealtimeConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			got, _ := json.Marshal(recvAll(t, conn))
			want, _ := json.Marshal(c.want)
			if !bytes.Equal(got, want) {
				t.Errorf("got %s\nwant %s", got, want)
			}
		})
	}
}

func TestOpenAIRealtimeSeparatesTheMessagesOfAReply(t *testing.T) {
	text := func(item, delta string) wsLine {
		return server("response.output_audio_transcript.delta", "item_id", item, "delta", delta)
	}
	lines := opened(server("response.created"), text("a", "One "), text("a", "moment."), text("b", "Sorry."), server("response.created"), text("c", "Hi."))
	conn, err := playServer(t, lines).Open(t.Context(), agent.RealtimeConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var got []string
	for _, ev := range recvAll(t, conn) {
		if ev.Kind == agent.RealtimeReplyText {
			got = append(got, ev.Text)
		}
	}
	if want := []string{"One ", "moment.", "\n\nSorry.", "Hi."}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The server refuses a reply while one is running. Our results would then wait
// for the caller to speak, so the connection asks again when it can.
func TestOpenAIRealtimeAsksAgainForARefusedReply(t *testing.T) {
	busy := server("error", "error", map[string]any{"code": "conversation_already_has_active_response", "message": "busy"})
	created, done := server("response.created"), server("response.done", "response", map[string]any{"status": "completed"})
	for name, lines := range map[string][]wsLine{
		"once it can":                {created, client("response.create"), busy, done, client("response.create"), created, done},
		"not when another one began": {created, client("response.create"), busy, created, done, client("conversation.item.truncate", "item_id", "x", "content_index", 0, "audio_end_ms", 5)},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := playServer(t, opened(lines...)).Open(t.Context(), agent.RealtimeConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.RequestReply(); err != nil {
				t.Fatal(err)
			}
			if name != "once it can" {
				for range 3 {
					if _, err := conn.Recv(); err != nil {
						t.Fatal(err)
					}
				}
				conn.Truncate("x", 5*time.Millisecond)
			}
			for _, ev := range recvAll(t, conn) {
				if ev.Kind == agent.RealtimeWarning {
					t.Errorf("the refusal came out as %+v", ev)
				}
			}
		})
	}
}

// A reply can end just before our cancel gets to the server. That isn't worth a
// warning.
func TestOpenAIRealtimeCancelsAReply(t *testing.T) {
	late := server("error", "error", map[string]any{"code": "response_cancel_not_active", "message": "no active response"})
	conn, err := playServer(t, opened(server("response.created"), client("response.cancel"), late, server("response.done", "response", map[string]any{"status": "cancelled"}))).Open(t.Context(), agent.RealtimeConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.CancelReply(); err != nil {
		t.Fatal(err)
	}
	evs := recvAll(t, conn)
	if len(evs) != 2 || evs[1].Kind != agent.RealtimeReplyDone || !evs[1].Cancelled {
		t.Errorf("got %+v", evs)
	}
}

func TestOpenAIRealtimeOpenErrors(t *testing.T) {
	for _, cfg := range []OpenAIRealtimeConfig{{Model: "m"}, {BaseURL: "u"}, {BaseURL: "u", Model: "m", AudioFormat: "audio/mp3"}} {
		if _, err := NewOpenAIRealtime(cfg); err == nil {
			t.Errorf("%+v: no error", cfg)
		}
	}
	lines := opened()
	lines[2] = server("error", "error", map[string]any{"message": "no voice called marin"})
	if _, err := playServer(t, lines).Open(t.Context(), agent.RealtimeConfig{}); err == nil || !strings.Contains(err.Error(), "no voice called marin") {
		t.Errorf("a refused setting: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bad key", 401) }))
	defer srv.Close()
	o, _ := NewOpenAIRealtime(OpenAIRealtimeConfig{BaseURL: srv.URL, Model: "m"})
	var refused *wshttp.DialError
	if _, err := o.Open(t.Context(), agent.RealtimeConfig{}); !errors.As(err, &refused) || refused.StatusCode != 401 {
		t.Errorf("a bad key: %v", err)
	}
}

const realtimeRecording = "testdata/openai_realtime_call.jsonl"

// refundDesk is the Runner for the recorded call. A tool's name has a dot,
// which the server doesn't take.
func refundDesk(t *testing.T, o *OpenAIRealtime, ran *[]string) *agent.Runner {
	src := agent.NewFuncSource()
	add := func(name, about, result string) {
		def := core.ToolDef{Name: name, Description: about, InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string", "description": "The caller's full name."}}, "required": []string{"name"}}}
		if err := src.AddToolFunc(def, func(_ context.Context, args map[string]any) (*core.ToolResult, error) {
			*ran = append(*ran, fmt.Sprintf("%s %v", name, args["name"]))
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: result}}}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("find_order", "Find the caller's last order.", "a green road bicycle, 1917 dollars and 21 cents, delivered on Monday, paid by credit card")
	add("order.refund", "Refund the caller's last order. Ask them first.", "refunded")
	r, err := agent.NewRunner(agent.RunnerConfig{Realtime: o, Tools: src, Instructions: "You answer a shop's phone. Find the caller's order with find_order. Then describe the order and the refund in three full sentences, and ask whether to go ahead. Call order_refund only after they agree."})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestOpenAIRealtimeReplaysACall runs a whole session against what OpenAI's
// server sent in a real one. The server side checks every message we send.
func TestOpenAIRealtimeReplaysACall(t *testing.T) {
	raw, err := os.ReadFile(realtimeRecording)
	if err != nil {
		t.Fatal(err)
	}
	var lines []wsLine
	for l := range bytes.Lines(raw) {
		var line wsLine
		if err := json.Unmarshal(l, &line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	var ran []string
	res, err := refundDesk(t, playServer(t, lines), &ran).RunRealtime(t.Context(), agent.RealtimeRequest{Audio: make(chan []byte), Speaker: cutOnly(lines)})
	if err != nil {
		t.Fatal(err)
	}
	checkRefundCall(t, res, ran)
}

// cutSpeaker is silent except where the recorded caller cut in.
type cutSpeaker struct{ cuts []string }

func (*cutSpeaker) Play(string, []byte) {}
func (s *cutSpeaker) Stop() []agent.Interruption {
	if len(s.cuts) == 0 {
		return nil
	}
	id := s.cuts[0]
	s.cuts = s.cuts[1:]
	if id == "" {
		return nil
	}
	return []agent.Interruption{{ItemID: id, Heard: time.Second, Length: 10 * time.Second}}
}

// cutOnly answers each Stop as the recorded Speaker did: the item it cut, or
// nothing.
func cutOnly(lines []wsLine) *cutSpeaker {
	s := &cutSpeaker{}
	for i, l := range lines {
		if l.Msg["type"] != "input_audio_buffer.speech_started" {
			continue
		}
		cut := ""
		for _, n := range lines[i+1:] {
			if n.Msg["type"] == "input_audio_buffer.speech_started" {
				break
			}
			if n.Msg["type"] == "conversation.item.truncate" {
				cut, _ = n.Msg["item_id"].(string)
				break
			}
		}
		s.cuts = append(s.cuts, cut)
	}
	return s
}

// checkRefundCall says what has to be true of the call, live or replayed.
func checkRefundCall(t *testing.T, res *agent.RealtimeResult, ran []string) {
	t.Helper()
	var talk strings.Builder
	for _, m := range res.Messages {
		fmt.Fprintf(&talk, "%s: %s", m.Role, m.Text)
		for _, c := range m.ToolCalls {
			fmt.Fprintf(&talk, " [%s %s]", c.Name, c.Args.Raw())
		}
		talk.WriteString("\n")
	}
	t.Logf("usage %+v, ran %q\n%s", res.Usage, ran, talk.String())
	names := make([]string, len(ran))
	for i, r := range ran {
		names[i], _, _ = strings.Cut(r, " ")
	}
	if !slices.Equal(names, []string{"find_order", "order.refund"}) {
		t.Errorf("ran %q", ran)
	}
	if len(res.Interruptions) != 1 {
		t.Errorf("interruptions: %+v", res.Interruptions)
	}
	cut := slices.IndexFunc(res.Messages, func(m agent.Message) bool { return m.Interrupted })
	if cut < 0 || res.Messages[cut].Text == "" || len(res.Messages[cut].Text) > 80 {
		t.Errorf("no message has only the start of a reply:\n%s", talk.String())
	}
	// The server may split one line at a pause, so this doesn't count them.
	var said []string
	for _, m := range res.Messages {
		if m.Role == agent.RoleUser {
			said = append(said, m.Text)
		}
	}
	words := strings.ToLower(strings.Join(said, " "))
	for _, w := range []string{"78260", "go ahead", "thank you"} {
		if !strings.Contains(words, w) {
			t.Errorf("the caller's %q is missing from %q", w, words)
		}
	}
	if res.Usage.InputTokens == 0 {
		t.Error("no usage")
	}
}

// trimmed is a message for the recording, or nil to leave it out. It drops the
// audio and what the session doesn't use.
func trimmed(sent bool, data []byte) *wsLine {
	l := &wsLine{Sent: sent}
	if json.Unmarshal(data, &l.Msg) != nil {
		return nil
	}
	typ, _ := l.Msg["type"].(string)
	if !sent {
		// The server sends its settings back, and they are long.
		delete(l.Msg, "session")
	}
	switch typ {
	case "input_audio_buffer.append", "rate_limits.updated":
		return nil
	case "response.output_audio.delta":
		l.Msg = maps.Clone(l.Msg)
		l.Msg["delta"] = "/w=="
	}
	return l
}
