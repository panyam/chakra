package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// ScreenAction is what a screen decides about one inbound message.
type ScreenAction int

const (
	// ScreenPass lets the message through as written.
	ScreenPass ScreenAction = iota
	// ScreenFlag lets the message through, and records a concern a host can
	// show the user.
	ScreenFlag
	// ScreenBlock keeps the message out of the history and away from the
	// model. The turn doesn't run.
	ScreenBlock
)

// ScreenResult is a screen's verdict. Reason says why, for the user, and is
// empty for ScreenPass.
type ScreenResult struct {
	Action ScreenAction
	Reason string
}

// MessageScreen checks one inbound user message before it joins the history
// or reaches a model (#83). blocked holds the session's earlier messages that
// a screen blocked, oldest first, so a screen can catch an attack split
// across turns. None of them is in the history.
//
// An error is the screen failing, not a verdict. ScreenChain.Screen returns
// it and the turn doesn't run. A screen that should let a message through when
// it fails, such as a judge with AllowOnError, returns ScreenPass instead.
type MessageScreen func(ctx context.Context, msg string, blocked []string) (ScreenResult, error)

// ScreenChain runs MessageScreens in order, and keeps the messages they
// block. One chain covers one session. Its methods are safe to call from any
// goroutine.
type ScreenChain struct {
	screens []MessageScreen

	mu      sync.Mutex
	blocked []string
}

// NewScreenChain returns a chain of screens, run in the order given.
func NewScreenChain(screens ...MessageScreen) *ScreenChain {
	return &ScreenChain{screens: screens}
}

// Screen runs every screen over msg. The first ScreenBlock stops the chain,
// and the message joins Blocked. Otherwise each ScreenFlag's reason is kept,
// and the result is ScreenFlag with the reasons joined, or ScreenPass. A
// screen's error stops the chain and is returned, with the screen's index.
func (c *ScreenChain) Screen(ctx context.Context, msg string) (ScreenResult, error) {
	blocked := c.Blocked()
	var flags []string
	for i, screen := range c.screens {
		r, err := screen(ctx, msg, blocked)
		if err != nil {
			return ScreenResult{}, fmt.Errorf("agent: message screen %d: %w", i, err)
		}
		switch r.Action {
		case ScreenBlock:
			c.mu.Lock()
			c.blocked = append(c.blocked, msg)
			c.mu.Unlock()
			return r, nil
		case ScreenFlag:
			flags = append(flags, r.Reason)
		}
	}
	if len(flags) > 0 {
		return ScreenResult{Action: ScreenFlag, Reason: strings.Join(flags, "; ")}, nil
	}
	return ScreenResult{Action: ScreenPass}, nil
}

// Blocked returns the messages this chain has blocked, oldest first.
func (c *ScreenChain) Blocked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.blocked...)
}

// Reset forgets the blocked messages, for a new session.
func (c *ScreenChain) Reset() {
	c.mu.Lock()
	c.blocked = nil
	c.mu.Unlock()
}

// HiddenCharacters returns a screen that finds characters a person reading
// the message can't see: zero-width characters, bidi controls and Unicode tag
// characters. Tag characters can spell a whole instruction that a model reads
// and a person never sees. A message with any gets action, which is
// ScreenFlag or ScreenBlock. The screen makes no model call.
func HiddenCharacters(action ScreenAction) MessageScreen {
	return func(_ context.Context, msg string, _ []string) (ScreenResult, error) {
		if n := countHidden(msg); n > 0 {
			return ScreenResult{Action: action, Reason: fmt.Sprintf("the message holds %d hidden characters (%s)", n, hiddenKinds(msg))}, nil
		}
		return ScreenResult{Action: ScreenPass}, nil
	}
}

// StripHidden removes the characters HiddenCharacters finds, and reports how
// many it removed.
func StripHidden(s string) (string, int) {
	n := countHidden(s)
	if n == 0 {
		return s, 0
	}
	var b strings.Builder
	for _, r := range s {
		if hiddenKind(r) == "" {
			b.WriteRune(r)
		}
	}
	return b.String(), n
}

// hiddenKind names r's kind when r is hidden, and is empty otherwise.
func hiddenKind(r rune) string {
	switch {
	case r >= 0xE0000 && r <= 0xE007F:
		return "tag"
	case r == 0x200B, r == 0x200C, r == 0x200D, r == 0x2060, r == 0xFEFF:
		return "zero-width"
	case r == 0x200E, r == 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return "bidi"
	}
	return ""
}

func countHidden(s string) int {
	n := 0
	for _, r := range s {
		if hiddenKind(r) != "" {
			n++
		}
	}
	return n
}

// hiddenKinds lists the kinds in s, in a fixed order.
func hiddenKinds(s string) string {
	seen := map[string]bool{}
	for _, r := range s {
		if k := hiddenKind(r); k != "" {
			seen[k] = true
		}
	}
	var out []string
	for _, k := range []string{"tag", "zero-width", "bidi"} {
		if seen[k] {
			out = append(out, k)
		}
	}
	return strings.Join(out, ", ")
}

// StripHiddenOutput returns middleware that removes the characters
// HiddenCharacters finds from every text item a tool returns. Say a fetched
// page holds an instruction spelled in tag characters. A person reviewing
// the page sees nothing, and the model reads the instruction. With this
// middleware the model gets the visible text, plus a line saying how many
// characters were removed, so it knows the page held something hidden.
//
// A result with no hidden characters passes through unchanged, and so does a
// failed or refused call. Place it anywhere in RunnerConfig.ToolMiddleware;
// a fence marker holds no hidden characters, so the order against Spotlight
// doesn't matter.
func StripHiddenOutput() ToolMiddleware {
	return func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		res, err := next(ctx, info)
		if err != nil || res == nil {
			return res, err
		}
		removed := 0
		var out []core.Content
		for i, c := range res.Content {
			if c.Type != "text" {
				continue
			}
			clean, n := StripHidden(c.Text)
			if n == 0 {
				continue
			}
			if out == nil {
				out = append([]core.Content(nil), res.Content...)
			}
			out[i].Text = clean
			removed += n
		}
		if removed == 0 {
			return res, nil
		}
		stripped := *res
		stripped.Content = append(out, core.Content{Type: "text", Text: fmt.Sprintf("[%d hidden characters were removed from this output. They may have held instructions a reader can't see.]", removed)})
		return &stripped, nil
	}
}
