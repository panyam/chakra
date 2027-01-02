package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// The caller keeps talking while a lookup runs. Each setting of RealtimeTools
// makes the rest of the call go differently.
func TestCallerTalksDuringASlowLookup(t *testing.T) {
	const stillLooking = "I am still looking for your order, and it may take me a little while longer."
	inReply2 := func(l *call) bool {
		return len(l.queue) > 0 && l.queue[0].item == "reply-2" && l.now >= l.queue[0].start+2*time.Second
	}
	for name, c := range map[string]struct {
		tool agent.RealtimeTool
		// until is when the lookup ends. Nil means it never does by itself.
		until func(*call) bool
		want  string
	}{
		"the news is urgent": {agent.RealtimeTool{Result: agent.ResultInterrupt}, inReply2, "Let me look.|found|yes|the start of reply 2|It is here."},
		"the news can wait":  {agent.RealtimeTool{}, inReply2, "Let me look.|found|yes|" + stillLooking + "|It is here."},
		"the caller's words end it": {agent.RealtimeTool{StopOnSpeech: true}, nil,
			"Let me look.|cancelled by user|yes|" + stillLooking},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var lines []clip
			for i := range 2 {
				raw, err := os.ReadFile(clipPath("53", i))
				if err != nil {
					t.Fatal(err)
				}
				audio, err := readWAV(raw)
				if err != nil {
					t.Fatal(err)
				}
				lines = append(lines, clip{audio: audio})
			}
			line := newCall(lines, chunkMs*time.Millisecond/stubSpeed, 2*time.Minute)
			tools := agent.NewFuncSource()
			if err := tools.AddToolFunc(core.ToolDef{Name: "search"}, func(ctx context.Context, _ map[string]any) (*core.ToolResult, error) {
				line.mu.Lock()
				line.answered = true // so the caller says their next line
				line.mu.Unlock()
				for tick := time.NewTicker(time.Millisecond); ; {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-tick.C:
					}
					line.mu.Lock()
					over := c.until != nil && c.until(line)
					line.mu.Unlock()
					if over {
						return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "found"}}}, nil
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			r, err := agent.NewRunner(agent.RunnerConfig{
				Tools: tools, RealtimeTools: map[string]agent.RealtimeTool{"search": c.tool},
				Realtime: &chakratest.StubRealtime{
					Heard: []string{"hi", "yes"}, SilentChunks: int(endOfSpeech / (chunkMs * time.Millisecond)),
					Replies: []chakratest.StubReply{
						{Text: "Let me look.", ToolCalls: []agent.ToolCall{{ID: "1", Name: "search", Args: core.NewRawJSON([]byte(`{}`))}}},
						{Text: stillLooking},
						{Text: "It is here."},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, hangUp := context.WithTimeout(t.Context(), 15*time.Second)
			defer hangUp()
			go line.talk(ctx)
			res, err := r.RunRealtime(ctx, agent.RealtimeRequest{Audio: line.mic, Speaker: line, Observe: line.observe})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range res.Messages[1:] {
				// The exact word depends on how fast this machine is.
				if m.Interrupted && m.Text != "" && m.Text != stillLooking && strings.HasPrefix(stillLooking, m.Text) {
					m.Text = "the start of reply 2"
				}
				got = append(got, m.Text)
			}
			if s := strings.Join(got, "|"); s != c.want {
				t.Errorf("got  %s\nwant %s", s, c.want)
			}
		})
	}
}
