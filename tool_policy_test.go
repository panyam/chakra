package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func TestSlogRecorderLogsEachDecision(t *testing.T) {
	var buf bytes.Buffer
	r := SlogRecorder{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	req := PolicyRequest{
		Call:      taintCall("pay", false, true),
		Principal: &core.Claims{Subject: "alice", Tenant: "acme"},
		Session:   SessionFacts{Seen: []ContentSource{{"read_emails", ProvenanceWorld}}, Calls: map[string]int{"read_emails": 1}},
	}
	r.Record(context.Background(), DecisionRecord{Request: req, Decision: PolicyDecision{Allow: true}})
	r.Record(context.Background(), DecisionRecord{Request: req, Decision: PolicyDecision{Policy: "no-pay-after-outside", Reason: "a payment after outside content"}, Err: errors.New("x")})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), buf.String())
	}
	for _, want := range []string{"level=INFO", `msg="tool call allowed"`, "tool=pay", "principal=acme/alice", `session="seen=[world:read_emails] calls=map[read_emails:1]"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("allow line lacks %s:\n%s", want, lines[0])
		}
	}
	for _, want := range []string{"level=WARN", `msg="tool call denied"`, "policy=no-pay-after-outside", `reason="a payment after outside content"`, "error=x"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("deny line lacks %s:\n%s", want, lines[1])
		}
	}
}
