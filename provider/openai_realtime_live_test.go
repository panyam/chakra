package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// TestOpenAIRealtimeLive holds a real call on OpenAI's server, with recorded
// speech from the voice exercise. The caller cuts in on the second line. It
// takes about a minute and costs about 15 cents. Run it with:
//
//	CHAKRA_REALTIME_MODEL=gpt-realtime-2.1 go test -run OpenAIRealtimeLive -v ./provider
//
// The key comes from OPENAI_API_KEY. CHAKRA_REALTIME_RECORD=1 also writes the
// recording that TestOpenAIRealtimeReplaysACall plays.
func TestOpenAIRealtimeLive(t *testing.T) {
	model := os.Getenv("CHAKRA_REALTIME_MODEL")
	if model == "" {
		t.Skip("CHAKRA_REALTIME_MODEL is not set")
	}
	o, err := NewOpenAIRealtime(OpenAIRealtimeConfig{BaseURL: "https://api.openai.com/v1", APIKey: os.Getenv("OPENAI_API_KEY"), Model: model, Voice: "marin", AudioFormat: AudioPCMU, EndOfSpeech: 900 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var recording bytes.Buffer
	o.tap = func(sent bool, data []byte) {
		if l := trimmed(sent, data); l != nil {
			raw, _ := json.Marshal(l)
			mu.Lock()
			defer mu.Unlock()
			recording.Write(append(raw, '\n'))
		}
	}
	line := newPhoneLine(t, "53-1", "53-2", "53-3")
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	go line.talk(ctx)
	var ran []string
	res, err := refundDesk(t, o, &ran).RunRealtime(ctx, agent.RealtimeRequest{Audio: line.mic, Speaker: line, Observe: func(ev agent.RealtimeEvent) {
		if ev.Kind == agent.RealtimeWarning {
			t.Errorf("the server complained: %s", ev.Error)
		}
		if ev.Kind == agent.RealtimeReplyDone && len(ev.ToolCalls) == 0 && !ev.Cancelled {
			line.mu.Lock()
			line.answered = true
			line.mu.Unlock()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	checkRefundCall(t, res, ran)
	if os.Getenv("CHAKRA_REALTIME_RECORD") != "" && !t.Failed() {
		if err := os.WriteFile(realtimeRecording, recording.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOpenAIRealtimeLiveInterrupt has a tool whose result cuts the model off
// while it still generates a reply. It takes about half a minute and costs
// about 10 cents. Run it as above.
func TestOpenAIRealtimeLiveInterrupt(t *testing.T) {
	model := os.Getenv("CHAKRA_REALTIME_MODEL")
	if model == "" {
		t.Skip("CHAKRA_REALTIME_MODEL is not set")
	}
	o, err := NewOpenAIRealtime(OpenAIRealtimeConfig{BaseURL: "https://api.openai.com/v1", APIKey: os.Getenv("OPENAI_API_KEY"), Model: model, Voice: "marin", AudioFormat: AudioPCMU, EndOfSpeech: 900 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	line := newPhoneLine(t, "53-1", "53-2")
	ready := func() {
		line.mu.Lock()
		defer line.mu.Unlock()
		line.answered = true
	}
	// The tool ends once the model has counted aloud for two seconds. By then
	// it is still generating the rest.
	counting := make(chan struct{})
	tools := agent.NewFuncSource()
	started := false
	if err := tools.AddToolFunc(core.ToolDef{Name: "watch_alarm", Description: "Watches the fire alarm, and returns when it goes off.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}}, func(ctx context.Context, _ map[string]any) (*core.ToolResult, error) {
		if started {
			return nil, errors.New("you are watching it already")
		}
		started = true
		ready()
		select {
		case <-counting:
		case <-ctx.Done():
		}
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "FIRE ALARM in the building. Tell the caller to leave now."}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	r, err := agent.NewRunner(agent.RunnerConfig{
		Realtime: o, Tools: tools, RealtimeTools: map[string]agent.RealtimeTool{"watch_alarm": {Result: agent.ResultInterrupt}},
		Instructions: "When the caller first speaks, call watch_alarm once and say nothing. Each time they speak after that, count aloud from one to fifty in words, whatever they said, and never call watch_alarm again. When watch_alarm reports an alarm, stop counting for good and tell the caller about it in one sentence.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	go line.talk(ctx)
	cancels, replying, begun := 0, false, time.Now()
	var once sync.Once
	res, err := r.RunRealtime(ctx, agent.RealtimeRequest{Audio: line.mic, Speaker: line, Observe: func(ev agent.RealtimeEvent) {
		if ev.Kind != agent.RealtimeReplyAudio && ev.Kind != agent.RealtimeReplyText {
			t.Logf("%.1fs %s %s, cancelled %v", time.Since(begun).Seconds(), ev.Kind, ev.ItemID, ev.Cancelled)
		}
		switch ev.Kind {
		case agent.RealtimeWarning:
			t.Errorf("the server complained: %s", ev.Error)
		case agent.RealtimeReplyAudio:
			once.Do(func() { time.AfterFunc(2*time.Second, func() { close(counting) }) })
		case agent.RealtimeReplyStarted:
			replying = true
		case agent.RealtimeReplyDone:
			// The server can also cancel a reply that it never started.
			if ev.Cancelled && replying {
				cancels++
			} else if !ev.Cancelled && len(ev.ToolCalls) == 0 {
				ready()
			}
			replying = false
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	var cut, last string
	for _, m := range res.Messages {
		t.Logf("%s (interrupted %v): %s %v", m.Role, m.Interrupted, m.Text, m.ToolCalls)
		if m.Interrupted {
			cut = m.Text
		}
		if m.Role == agent.RoleAssistant {
			last = m.Text
		}
	}
	if cancels != 1 || cut == "" || len(cut) > 60 || !strings.Contains(strings.ToLower(last), "alarm") || len(res.Interruptions) != 0 {
		t.Errorf("%d replies cancelled, kept %q, ended with %q, interruptions %+v", cancels, cut, last, res.Interruptions)
	}
}

// phoneLine plays clips in real time. It cuts in on the reply to the first
// one, and waits for the other replies to end.
type phoneLine struct {
	clips [][]byte
	mic   chan []byte

	mu         sync.Mutex
	said       int
	answered   bool
	queue      []playing
	start, end time.Time
}

type playing struct {
	item       string
	start, end time.Time
}

func newPhoneLine(t *testing.T, clips ...string) *phoneLine {
	t.Helper()
	line := &phoneLine{mic: make(chan []byte)}
	for _, clip := range clips {
		raw, err := os.ReadFile("../examples/voice/testdata/clips/" + clip + ".wav")
		if err != nil {
			t.Fatal(err)
		}
		line.clips = append(line.clips, raw[bytes.Index(raw, []byte("data"))+8:])
	}
	return line
}

func (p *phoneLine) talk(ctx context.Context) {
	defer close(p.mic)
	var saying []byte
	for tick := time.NewTicker(50 * time.Millisecond); ; {
		p.mu.Lock()
		if now := time.Now(); len(saying) == 0 && (p.said == 0 || p.answered) {
			ended := now.After(p.end.Add(700 * time.Millisecond))
			switch {
			case p.said == len(p.clips):
				if ended {
					p.mu.Unlock()
					return
				}
			case ended, p.said == 1 && now.After(p.start.Add(1500*time.Millisecond)):
				saying, p.answered = p.clips[p.said], false
				p.said++
			}
		}
		p.mu.Unlock()
		chunk := bytes.Repeat([]byte{0xFF}, 400)
		saying = saying[copy(chunk, saying):]
		select {
		case p.mic <- chunk:
		case <-ctx.Done():
			return
		}
		<-tick.C
	}
}

func (p *phoneLine) Play(item string, audio []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := len(p.queue); n == 0 || p.queue[n-1].item != item {
		p.start = time.Now()
		if p.end.After(p.start) {
			p.start = p.end
		}
		p.end = p.start
		p.queue = append(p.queue, playing{item, p.start, p.end})
	}
	p.end = p.end.Add(time.Duration(len(audio)) * time.Second / 8000)
	p.queue[len(p.queue)-1].end = p.end
}

func (p *phoneLine) Stop() []agent.Interruption {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var cut []agent.Interruption
	for _, q := range p.queue {
		if now.Before(q.end) {
			cut = append(cut, agent.Interruption{ItemID: q.item, Heard: max(0, now.Sub(q.start)), Length: q.end.Sub(q.start)})
		}
	}
	p.queue, p.end = nil, now
	return cut
}
