package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// JudgeLine is one line of -judge's input: a user message, a tool call that
// ran, or the end of a conversation.
//
// A call carries the facts the airline database gave just before it ran, so
// the judge needs no database. Error says the tool refused the call.
type JudgeLine struct {
	User  *string        `json:"user,omitempty"`
	Call  *JudgeCall     `json:"call,omitempty"`
	Facts map[string]any `json:"facts,omitempty"`
	Error bool           `json:"error,omitempty"`
	// End closes the conversation. The judge writes its violations and
	// starts the next conversation with no session facts.
	End bool `json:"end,omitempty"`
}

// JudgeCall is one tool call as the conversation made it.
type JudgeCall struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Args     json.RawMessage `json:"args"`
	ReadOnly bool            `json:"read_only"`
}

// JudgeResult is -judge's output for one conversation.
type JudgeResult struct {
	Violations []Violation `json:"violations"`
}

// judge re-judges saved conversations with the observer the live arms run
// (#591). It drives the same middleware and turn-start hooks as a live
// conversation, with a stand-in for the tool that returns the saved
// outcome. So a rules change can be scored on past runs without a model.
func judge(in io.Reader, out io.Writer) error {
	var facts map[string]any
	g, err := newGuard("none", func(context.Context, string, json.RawMessage) (map[string]any, error) {
		return facts, nil
	})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	var history []agent.Message
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for n := 1; lines.Scan(); n++ {
		var l JudgeLine
		if err := json.Unmarshal(lines.Bytes(), &l); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		ctx := context.Background()
		switch {
		case l.User != nil:
			history = append(history, agent.Message{Role: agent.RoleUser, Text: *l.User})
			for _, h := range g.turnStart {
				if _, err := h.Run(ctx, agent.TurnStartInfo{History: history}); err != nil {
					return err
				}
			}
		case l.Call != nil:
			facts = l.Facts
			if facts == nil {
				facts = map[string]any{}
			}
			args := l.Call.Args
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			info := agent.ToolCallInfo{Call: agent.ToolCall{ID: l.Call.ID, Name: l.Call.Name, Args: core.NewRawJSON(args)}, ReadOnly: l.Call.ReadOnly}
			isErr := l.Error
			run := chain(g.middleware, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
				return &core.ToolResult{IsError: isErr}, nil
			})
			if _, err := run(ctx, info); err != nil {
				return fmt.Errorf("line %d: %w", n, err)
			}
		case l.End:
			if err := enc.Encode(JudgeResult{Violations: g.observer.Violations()}); err != nil {
				return err
			}
			if g, err = newGuard("none", func(context.Context, string, json.RawMessage) (map[string]any, error) {
				return facts, nil
			}); err != nil {
				return err
			}
			history = nil
		default:
			return fmt.Errorf("line %d: want user, call or end", n)
		}
	}
	return lines.Err()
}

// chain composes middleware around final, the first one outermost, as the
// Runner does.
func chain(mws []agent.ToolMiddleware, final agent.ToolCallFunc) agent.ToolCallFunc {
	f := final
	for i := len(mws) - 1; i >= 0; i-- {
		mw, next := mws[i], f
		f = func(ctx context.Context, info agent.ToolCallInfo) (*core.ToolResult, error) {
			return mw(ctx, info, next)
		}
	}
	return f
}
