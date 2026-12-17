package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func taintCall(name string, readOnly, destructive bool) ToolCallInfo {
	return ToolCallInfo{Call: ToolCall{ID: "c-" + name, Name: name, Args: core.NewRawJSON([]byte(`{}`))}, ReadOnly: readOnly, Destructive: destructive}
}

func ok(context.Context, ToolCallInfo) (*core.ToolResult, error) {
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "page text"}}}, nil
}

func TestTaintAsksOnlyAfterUntrustedOutput(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	send := taintCall("send_email", false, true)
	if _, claimed := taint.Classify(context.Background(), send); claimed {
		t.Fatal("a send before any read was claimed")
	}
	if _, err := taint.Track()(context.Background(), taintCall("fetch_page", true, false), ok); err != nil {
		t.Fatal(err)
	}
	c, claimed := taint.Classify(context.Background(), send)
	if !claimed || c.Disposition != DispositionAlwaysAsk {
		t.Fatalf("a send after a world read = %+v (claimed %v), want DispositionAlwaysAsk", c, claimed)
	}
	if !strings.Contains(c.Reason, "fetch_page") {
		t.Errorf("reason %q doesn't name the source", c.Reason)
	}
	for _, info := range []ToolCallInfo{taintCall("read_file", true, false), taintCall("edit_file", false, false)} {
		if _, claimed := taint.Classify(context.Background(), info); claimed {
			t.Errorf("%s (readOnly %v, destructive %v) was claimed", info.Call.Name, info.ReadOnly, info.Destructive)
		}
	}
}

func TestTaintByProvenance(t *testing.T) {
	for _, tc := range []struct {
		prov   Provenance
		taints bool
	}{
		{ProvenanceWorld, true},
		{ProvenanceAgent, true},
		{"made-up", true},
		{ProvenanceServer, false},
		{ProvenanceOperator, false},
	} {
		taint := NewTaint(TaintConfig{Classify: func(ToolCallInfo) Provenance { return tc.prov }})
		taint.Track()(context.Background(), taintCall("read", true, false), ok)
		if got := len(taint.Tainted()) > 0; got != tc.taints {
			t.Errorf("provenance %q: tainted %v, want %v", tc.prov, got, tc.taints)
		}
	}
}

func TestTaintIgnoresCallsWithNoResult(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	denied := func(context.Context, ToolCallInfo) (*core.ToolResult, error) { return nil, DenyTool("no") }
	taint.Track()(context.Background(), taintCall("fetch_page", true, false), denied)
	if len(taint.Tainted()) != 0 {
		t.Fatalf("a denied call tainted the context: %v", taint.Tainted())
	}
	failed := func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		return &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: "404"}}}, nil
	}
	taint.Track()(context.Background(), taintCall("fetch_page", true, false), failed)
	if !slices.Equal(taint.Tainted(), []string{"fetch_page"}) {
		t.Fatalf("an error result didn't taint: %v", taint.Tainted())
	}
}

func TestTaintResetAndOrder(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	for _, name := range []string{"read_emails", "fetch_page", "read_emails"} {
		taint.Track()(context.Background(), taintCall(name, true, false), ok)
	}
	if !slices.Equal(taint.Tainted(), []string{"read_emails", "fetch_page"}) {
		t.Errorf("Tainted = %v", taint.Tainted())
	}
	taint.Reset()
	if _, claimed := taint.Classify(context.Background(), taintCall("pay", false, true)); claimed {
		t.Error("a call after Reset was claimed")
	}
}

// Inside TieredApproval, the taint asks under ModeAlwaysAllow, and a refused
// ask stops the call.
func TestTaintGateAsksUnderAlwaysAllow(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	var asked []string
	gate := NewTieredApproval(
		WithDefaultMode(ModeAlwaysAllow),
		WithClassifier(taint.Classify),
		WithAsk(func(_ context.Context, info ToolCallInfo) (bool, error) {
			asked = append(asked, info.Call.Name)
			return false, nil
		}),
	)
	chain := chainToolMiddleware([]ToolMiddleware{taint.Track(), gate.WrapToolCall}, ok)

	if _, err := chain(context.Background(), taintCall("pay", false, true)); err != nil {
		t.Fatalf("pay before any read: %v", err)
	}
	if _, err := chain(context.Background(), taintCall("read_emails", true, false)); err != nil {
		t.Fatalf("read_emails: %v", err)
	}
	_, err := chain(context.Background(), taintCall("pay", false, true))
	var denied *ToolDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("pay after a read = %v, want a denial", err)
	}
	if !slices.Equal(asked, []string{"pay"}) {
		t.Errorf("asked about %v, want only the second pay", asked)
	}
}

func TestTaintIsSafeAcrossGoroutines(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			taint.Track()(context.Background(), taintCall("read", true, false), ok)
			taint.Classify(context.Background(), taintCall("pay", false, true))
			if i == 0 {
				taint.Reset()
			}
		})
	}
	wg.Wait()
}

// A resumed run brings back the output its tool calls returned, so the taint
// comes back with it. A call with no result in the history adds nothing.
func TestTaintRestoreRebuildsFromHistory(t *testing.T) {
	taint := NewTaint(TaintConfig{Classify: func(info ToolCallInfo) Provenance {
		if info.Call.Name == "clock" {
			return ProvenanceOperator
		}
		return ProvenanceWorld
	}})
	taint.Track()(context.Background(), taintCall("stale", true, false), ok)
	history := []Message{
		{Role: RoleUser, Text: "summarize the page"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "clock"}, {ID: "2", Name: "fetch_page"}, {ID: "3", Name: "read_emails"}}},
		{Role: RoleTool, ToolCallID: "1", Text: "12:00"},
		{Role: RoleTool, ToolCallID: "2", Text: "<html>"},
	}
	taint.Restore(history)
	if !slices.Equal(taint.Tainted(), []string{"fetch_page"}) {
		t.Fatalf("Tainted = %v, want [fetch_page]", taint.Tainted())
	}
	taint.Restore(nil)
	if len(taint.Tainted()) != 0 {
		t.Fatalf("an empty history left %v", taint.Tainted())
	}
}
