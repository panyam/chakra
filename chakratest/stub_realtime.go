package chakratest

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// StubReply scripts one reply of a StubRealtime. Give it Text, ToolCalls or
// both.
type StubReply struct {
	Text      string
	ToolCalls []agent.ToolCall
}

// StubRealtime is a voice model with a script. It listens to the audio, so a
// recorded caller can talk to it with no network (#625).
//
// It hears speech in any chunk that isn't silent, and the end of speech after
// SilentChunks silent ones. Then it gives the next line of Heard as the
// caller's words, and plays the next reply. A reply arrives whole, as fast as
// the session reads it, and its audio lasts about as long as a person takes to
// say the text. Past the end of Replies, the server ends the session.
type StubRealtime struct {
	// Heard is what the caller said, one line per message.
	Heard []string
	// Replies play in order, one after each message or RequestReply.
	Replies []StubReply
	// WordsLast makes the caller's words arrive after the reply to them, as a
	// real server sometimes does.
	WordsLast bool
	// SilentChunks is how many silent chunks end a message. Zero means 10.
	SilentChunks int
	// BytesPerSecond is the reply audio's rate. Zero means 8000, phone audio.
	BytesPerSecond int

	mu   sync.Mutex
	sent []string
}

// Sent lists what the Runner told the model, apart from audio, as
// "result <call id>: <text>", "reply", "cancel" and "truncate <item> <heard>".
func (s *StubRealtime) Sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

// Open implements agent.Realtime. Each session starts the script again.
func (s *StubRealtime) Open(ctx context.Context, _ agent.RealtimeConfig) (agent.RealtimeConn, error) {
	return &stubCall{stub: s, ctx: ctx, more: make(chan struct{}, 1), closed: make(chan struct{})}, nil
}

type stubCall struct {
	stub   *StubRealtime
	ctx    context.Context
	more   chan struct{}
	closed chan struct{}
	once   sync.Once

	mu       sync.Mutex
	queue    []agent.RealtimeEvent
	over     bool
	speaking bool
	quiet    int
	heard    int
	replied  int
}

func (c *stubCall) AppendAudio(audio []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !silent(audio) {
		c.quiet = 0
		if !c.speaking {
			c.speaking = true
			c.push(agent.RealtimeEvent{Kind: agent.RealtimeSpeechStarted})
		}
		return nil
	}
	limit := c.stub.SilentChunks
	if limit == 0 {
		limit = 10
	}
	if c.quiet++; !c.speaking || c.quiet < limit {
		return nil
	}
	c.speaking = false
	c.heard++
	id := fmt.Sprintf("caller-%d", c.heard)
	words := agent.RealtimeEvent{Kind: agent.RealtimeHeard, ItemID: id, Error: "the script has no more words"}
	if c.heard <= len(c.stub.Heard) {
		words.Text, words.Error = c.stub.Heard[c.heard-1], ""
	}
	c.push(agent.RealtimeEvent{Kind: agent.RealtimeSpeechStopped, ItemID: id})
	if c.stub.WordsLast {
		c.reply()
		c.push(words)
		return nil
	}
	c.push(words)
	c.reply()
	return nil
}

// silent reports whether audio holds one value throughout, as digital silence
// does in PCM and in both phone formats.
func silent(audio []byte) bool {
	return len(audio) == 0 || strings.Count(string(audio), string(audio[:1])) == len(audio)
}

// reply plays the next scripted reply. Callers hold c.mu.
func (c *stubCall) reply() {
	if c.replied == len(c.stub.Replies) {
		c.over = true
		c.wake()
		return
	}
	r := c.stub.Replies[c.replied]
	c.replied++
	id := fmt.Sprintf("reply-%d", c.replied)
	c.push(agent.RealtimeEvent{Kind: agent.RealtimeReplyStarted})
	if r.Text != "" {
		rate := c.stub.BytesPerSecond
		if rate == 0 {
			rate = 8000
		}
		// People say about 15 letters a second.
		c.push(
			agent.RealtimeEvent{Kind: agent.RealtimeReplyText, ItemID: id, Text: r.Text},
			agent.RealtimeEvent{Kind: agent.RealtimeReplyAudio, ItemID: id, Audio: make([]byte, len(r.Text)*rate/15)},
		)
	}
	c.push(agent.RealtimeEvent{Kind: agent.RealtimeReplyDone, ToolCalls: r.ToolCalls, Usage: &agent.Usage{InputTokens: 100, OutputTokens: len(r.Text) / 4}})
}

func (c *stubCall) push(evs ...agent.RealtimeEvent) {
	c.queue = append(c.queue, evs...)
	c.wake()
}

func (c *stubCall) wake() {
	select {
	case c.more <- struct{}{}:
	default:
	}
}

func (c *stubCall) note(format string, args ...any) {
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	c.stub.sent = append(c.stub.sent, fmt.Sprintf(format, args...))
}

func (c *stubCall) SendToolResults(results []agent.Message) error {
	for _, m := range results {
		c.note("result %s: %s", m.ToolCallID, m.Text)
	}
	return nil
}

func (c *stubCall) RequestReply() error {
	c.note("reply")
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reply()
	return nil
}

// CancelReply only notes it, because a scripted reply arrives whole.
func (c *stubCall) CancelReply() error {
	c.note("cancel")
	return nil
}

func (c *stubCall) Truncate(itemID string, heard time.Duration) error {
	c.note("truncate %s %v", itemID, heard)
	return nil
}

func (c *stubCall) Recv() (agent.RealtimeEvent, error) {
	for {
		c.mu.Lock()
		if len(c.queue) > 0 {
			ev := c.queue[0]
			c.queue = c.queue[1:]
			c.mu.Unlock()
			return ev, nil
		}
		over := c.over
		c.mu.Unlock()
		if over {
			return agent.RealtimeEvent{}, io.EOF
		}
		select {
		case <-c.more:
		case <-c.closed:
			return agent.RealtimeEvent{}, io.EOF
		case <-c.ctx.Done():
			return agent.RealtimeEvent{}, context.Cause(c.ctx)
		}
	}
}

func (c *stubCall) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
