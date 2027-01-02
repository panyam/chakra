package main

import (
	"context"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// call is the caller's end of the line. It plays the recorded lines into the
// session and "listens" to the replies.
//
// Time here is the audio sent so far. So a stub run can send faster than a
// person speaks, and every measurement still comes out in call time.
type call struct {
	lines []clip
	// tick is how long one chunk takes to send. A live call needs chunkMs.
	tick time.Duration
	// limit ends a call that goes nowhere, in call time.
	limit time.Duration
	mic   chan []byte

	mu  sync.Mutex
	now time.Duration
	// next is the line to say next, and saying what is left of this one.
	next   int
	saying []byte
	// saidAt is when the last line ended, until the reply to it is heard.
	saidAt   time.Duration
	awaiting bool
	firsts   []time.Duration
	// answered is a whole reply with no tool call in it, since the last line.
	answered bool

	// queue has the replies since the last cut, and playStart and playEnd are
	// the last one's.
	queue              []playing
	playStart, playEnd time.Duration
	gaveUp             bool
	// texts is what the model wrote for each reply, heard or not.
	texts map[string]string
}

// playing is when a reply is on the line, in call time.
type playing struct {
	item       string
	start, end time.Duration
}

type clip struct {
	audio []byte
	// cutIn makes the caller interrupt the reply after this much of it. Zero
	// waits for the reply to end.
	cutIn time.Duration
}

// breath is the pause before the caller answers.
const breath = 600 * time.Millisecond

func newCall(lines []clip, tick, limit time.Duration) *call {
	return &call{lines: lines, tick: tick, limit: limit, mic: make(chan []byte), texts: map[string]string{}}
}

// talk sends audio until the caller hangs up or ctx ends.
func (c *call) talk(ctx context.Context) {
	defer close(c.mic)
	start := time.Now()
	for n := 1; ; n++ {
		chunk, more := c.step()
		if !more {
			return
		}
		select {
		case c.mic <- chunk:
		case <-ctx.Done():
			return
		}
		// Against the start, so a late chunk doesn't delay the rest.
		select {
		case <-time.After(time.Until(start.Add(time.Duration(n) * c.tick))):
		case <-ctx.Done():
			return
		}
	}
}

// step returns the next chunk, or false to hang up.
func (c *call) step() ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += chunkMs * time.Millisecond
	if c.now > c.limit {
		c.gaveUp = true
		return nil, false
	}
	if len(c.saying) == 0 && c.answered {
		replied := c.now > c.playEnd+breath
		if c.next == len(c.lines) {
			if replied {
				return nil, false
			}
		} else if cut := c.lines[c.next].cutIn; replied || cut > 0 && c.now >= c.playStart+cut {
			c.say()
		}
	} else if len(c.saying) == 0 && c.next == 0 {
		c.say()
	}
	chunk := make([]byte, chunkBytes)
	n := copy(chunk, c.saying)
	for i := n; i < len(chunk); i++ {
		chunk[i] = quiet
	}
	if n > 0 {
		if c.saying = c.saying[n:]; len(c.saying) == 0 {
			c.saidAt, c.awaiting, c.answered = c.now, true, false
		}
	}
	return chunk, true
}

func (c *call) say() {
	c.saying, c.answered = c.lines[c.next].audio, false
	c.next++
}

// Play implements agent.Speaker.
func (c *call) Play(item string, audio []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := len(c.queue); n == 0 || c.queue[n-1].item != item {
		c.playStart = max(c.now, c.playEnd)
		c.playEnd = c.playStart
		c.queue = append(c.queue, playing{item, c.playStart, c.playEnd})
		if c.awaiting {
			c.awaiting = false
			c.firsts = append(c.firsts, c.now-c.saidAt)
		}
	}
	c.playEnd += time.Duration(len(audio)) * time.Second / bytesPerSecond
	c.queue[len(c.queue)-1].end = c.playEnd
}

// Stop implements agent.Speaker.
func (c *call) Stop() []agent.Interruption {
	c.mu.Lock()
	defer c.mu.Unlock()
	var cut []agent.Interruption
	for _, p := range c.queue {
		if c.now < p.end {
			// A reply in the queue starts later than now.
			cut = append(cut, agent.Interruption{ItemID: p.item, Heard: max(0, c.now-p.start), Length: p.end - p.start})
		}
	}
	c.queue, c.playEnd = nil, min(c.now, c.playEnd)
	return cut
}

func (c *call) observe(ev agent.RealtimeEvent) {
	if ev.Kind == agent.RealtimeReplyText {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.texts[ev.ItemID] += ev.Text
		return
	}
	if ev.Kind != agent.RealtimeReplyDone || ev.Cancelled || len(ev.ToolCalls) > 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.saying) == 0 {
		c.answered = true
	}
}
