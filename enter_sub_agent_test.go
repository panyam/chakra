package agent

import (
	"context"
	"strings"
	"testing"
)

func TestEnterSubAgentGoesOneLevelDeeper(t *testing.T) {
	ctx, err := EnterSubAgent(context.Background(), "remote", 0)
	if err != nil {
		t.Fatalf("EnterSubAgent: %v", err)
	}
	if got := agentDepth(ctx); got != 1 {
		t.Fatalf("depth = %d, want 1", got)
	}
	if got := agentScope(ctx).String(); got != "remote" {
		t.Fatalf("scope = %q, want remote", got)
	}
}

func TestEnterSubAgentRefusesAtMaxDepth(t *testing.T) {
	ctx := withAgentDepth(context.Background(), 2)
	_, err := EnterSubAgent(ctx, "remote", 2)
	if err == nil || err.Error() != `sub-agent "remote" refused: max depth 2 reached` {
		t.Fatalf("err = %v, want the max-depth refusal", err)
	}
	ctx = withAgentDepth(context.Background(), 3)
	if _, err := EnterSubAgent(ctx, "remote", 0); err == nil || !strings.Contains(err.Error(), "max depth 3") {
		t.Fatalf("zero maxDepth: err = %v, want the default cap of 3", err)
	}
}

func TestEnterSubAgentTakesOneCallFromTheBudget(t *testing.T) {
	ctx := WithAgentCallBudget(context.Background(), 2)
	for i := 0; i < 2; i++ {
		if _, err := EnterSubAgent(ctx, "remote", 0); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	_, err := EnterSubAgent(ctx, "remote", 0)
	if err == nil || err.Error() != `sub-agent "remote" refused: call budget exhausted` {
		t.Fatalf("third call: err = %v, want the budget refusal", err)
	}
}
