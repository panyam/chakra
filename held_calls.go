package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// heldCalls are the turn's calls that a no held (step_asks.go) and that the
// model hasn't sent again. In #810 a model that had four calls held often sent
// three of them again, and said it was done. So the Runner lists what is left,
// once, before it accepts the answer.
type heldCalls struct {
	mu       sync.Mutex
	calls    []heldCall
	reminded bool
}

// heldCall is a call that didn't run, and the call the user said no to.
type heldCall struct{ call, declined ToolCall }

type heldCallsKey struct{}

// withHeldCalls gives a turn its own list. A sub-agent's turn has another.
func withHeldCalls(ctx context.Context) (context.Context, *heldCalls) {
	h := &heldCalls{}
	return context.WithValue(ctx, heldCallsKey{}, h), h
}

// heldCallsFrom returns nil outside a Runner's turn. Its methods allow that.
func heldCallsFrom(ctx context.Context) *heldCalls {
	h, _ := ctx.Value(heldCallsKey{}).(*heldCalls)
	return h
}

func (h *heldCalls) add(call, declined ToolCall) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, heldCall{call, declined})
}

// sent drops the held calls that a step's calls repeat. A model often words an
// email differently the second time, so each new call stands for the held call
// of the same tool that shares the most arguments with it, even if it shares
// none. A reminder about work that was done could get it done twice.
func (h *heldCalls) sent(calls []ToolCall) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range calls {
		best, most := -1, -1
		for i, held := range h.calls {
			if held.call.Name != c.Name {
				continue
			}
			if n := sharedArgs(held.call.Args, c.Args); n > most {
				best, most = i, n
			}
		}
		if best >= 0 {
			h.calls = append(h.calls[:best], h.calls[best+1:]...)
		}
	}
}

// sharedArgs counts the top-level arguments with the same value in both.
func sharedArgs(a, b core.RawJSON) int {
	var x, y map[string]json.RawMessage
	if json.Unmarshal(a.Raw(), &x) != nil || json.Unmarshal(b.Raw(), &y) != nil {
		return 0
	}
	n := 0
	for k, v := range x {
		if w, ok := y[k]; ok && bytes.Equal(v, w) {
			n++
		}
	}
	return n
}

// reminder lists the calls left, the first time the model finishes with any.
// It is "" after that. The turn needs three steps for it: this answer, the
// calls, and the answer after them. With fewer, a reminder could turn a
// finished turn into ErrMaxSteps.
func (h *heldCalls) reminder(stepsLeft int) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reminded || len(h.calls) == 0 || stepsLeft < 3 {
		return ""
	}
	h.reminded = true
	var b strings.Builder
	b.WriteString("These calls were held when the user declined another call of the same step. They never ran, and you didn't send them again:\n")
	for _, c := range h.calls {
		b.WriteString("- " + c.call.Name + " " + briefArgs(c.call.Args) + " (the user declined " + c.declined.Name + " " + briefArgs(c.declined.Args) + ")\n")
	}
	b.WriteString("Send each one that the user's request still needs. Leave out a call that says or assumes that the declined call ran, and don't send the declined call again. If none are needed, or you have a question for the user, give your answer again.")
	return b.String()
}
