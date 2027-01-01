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

	// playing is the reply on the line, which ends at playEnd.
	playing            string
	playStart, playEnd time.Duration
	// lengths is each reply's audio, by item.
	lengths map[string]time.Duration
	gaveUp  bool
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
	return &call{lines: lines, tick: tick, limit: limit, mic: make(chan []byte), lengths: map[string]time.Duration{}}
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
	if c.playing != item {
		c.playing, c.playStart = item, max(c.now, c.playEnd)
		c.playEnd = c.playStart
		if c.awaiting {
			c.awaiting = false
			c.firsts = append(c.firsts, c.now-c.saidAt)
		}
	}
	d := time.Duration(len(audio)) * time.Second / bytesPerSecond
	c.playEnd += d
	c.lengths[item] += d
}

// Stop implements agent.Speaker.
func (c *call) Stop() (string, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.playing == "" || c.now >= c.playEnd {
		return "", 0
	}
	// playStart is ahead of now while an earlier reply still plays.
	item, heard := c.playing, max(0, c.now-c.playStart)
	c.playing, c.playEnd = "", c.now
	return item, heard
}

func (c *call) observe(ev agent.RealtimeEvent) {
	if ev.Kind != agent.RealtimeReplyDone || ev.Cancelled || len(ev.ToolCalls) > 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.saying) == 0 {
		c.answered = true
	}
}
