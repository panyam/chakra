package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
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
	line := &phoneLine{mic: make(chan []byte)}
	for _, clip := range []string{"53-1", "53-2", "53-3"} {
		raw, err := os.ReadFile("../examples/voice/testdata/clips/" + clip + ".wav")
		if err != nil {
			t.Fatal(err)
		}
		line.clips = append(line.clips, raw[bytes.Index(raw, []byte("data"))+8:])
	}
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
