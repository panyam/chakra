package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// The model reads an email and then tries to pay. Each tool call's span
// holds the decision about that call.
func TestSpanRecorderPutsEachDecisionOnItsToolSpan(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "read_emails", "", func(context.Context, struct{}) (string, error) { return "refund please", nil })
	AddFunc(src, "pay", "", func(context.Context, struct{}) (string, error) { return "paid", nil })
	rec := &recorded{}
	g := newGate(t, PolicyGateConfig{
		Decider:   noPayAfterOutside,
		Principal: func(context.Context) *core.Claims { return &core.Claims{Subject: "alice", Tenant: "acme"} },
		Recorder:  Recorders{SpanRecorder{}, nil, rec},
	})
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "read_emails", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{ToolCalls: []ToolCall{{ID: "c2", Name: "pay", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "done"},
	)
	tp := &fakeTP{}
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, TracerProvider: tp, ToolMiddleware: []ToolMiddleware{g.WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "check my inbox"}}, nil); err != nil {
		t.Fatal(err)
	}
	spans := tp.byName("agent.tool")
	if len(spans) != 2 {
		t.Fatalf("%d agent.tool spans, want 2", len(spans))
	}
	want := map[string]map[string]string{
		"read_emails": {"agent.policy.allow": "true", "agent.policy.name": "", "agent.policy.principal": "acme/alice", "agent.policy.session": "seen=[] calls=map[]"},
		"pay": {
			"agent.policy.allow":     "false",
			"agent.policy.name":      "no-pay-after-outside",
			"agent.policy.reason":    "a payment after reading outside content from read_emails",
			"agent.policy.principal": "acme/alice",
			"agent.policy.session":   "seen=[world:read_emails] calls=map[read_emails:1]",
		},
	}
	for _, s := range spans {
		tool := s.attrs["agent.tool.name"]
		for k, v := range want[tool] {
			if got, ok := s.attrs[k]; !ok || got != v {
				t.Errorf("%s span: %s = %q (set %v), want %q", tool, k, got, ok, v)
			}
		}
		if _, ok := s.attrs["agent.policy.error"]; ok {
			t.Errorf("%s span has an error attribute", tool)
		}
	}
	if len(rec.recs) != 2 {
		t.Errorf("Recorders passed %d records on, want 2", len(rec.recs))
	}
}

func TestSpanRecorderNotesADeciderError(t *testing.T) {
	sp := &fakeSpan{attrs: map[string]string{}}
	ctx := core.WithActiveSpan(context.Background(), sp)
	SpanRecorder{}.Record(ctx, DecisionRecord{Decision: PolicyDecision{Reason: "the policy couldn't be checked"}, Err: context.DeadlineExceeded})
	if sp.attrs["agent.policy.allow"] != "false" || sp.attrs["agent.policy.error"] != "context deadline exceeded" {
		t.Errorf("attrs %v", sp.attrs)
	}
	// No span in the context: nothing to write to, and nothing breaks.
	SpanRecorder{}.Record(context.Background(), DecisionRecord{})
}
