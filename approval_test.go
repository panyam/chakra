package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
)

// countingAsk returns an AskFunc that always answers `answer`. It also returns
// a pointer to a count of how often the AskFunc was consulted. So a test can
// assert both the verdict and whether the ask seam was reached at all.
func countingAsk(answer bool) (AskFunc, *int) {
	n := 0
	return func(ctx context.Context, info ToolCallInfo) (bool, error) {
		n++
		return answer, nil
	}, &n
}

// gate runs the policy as middleware and reports the outcome for the
// assertions below. It reports whether the call was allowed through to next,
// and the reason when it was refused. A denial comes back as an error that
// wraps ToolDeniedError, not as a returned struct. So gate unwraps it once
// here instead of at every call site.
func gate(p *TieredApproval, info ToolCallInfo) (allowed bool, reason string, err error) {
	reached := false
	next := func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		reached = true
		return &core.ToolResult{}, nil
	}
	if _, e := p.WrapToolCall(context.Background(), info, next); e != nil {
		if r, ok := deniedReason(e); ok {
			return false, r, nil
		}
		return false, "", e
	}
	return reached, "", nil
}

func req(tool string, readOnly bool) ToolCallInfo {
	return ToolCallInfo{Call: ToolCall{Name: tool}, ReadOnly: readOnly}
}

func reqHints(tool string, readOnly, destructive bool) ToolCallInfo {
	return ToolCallInfo{Call: ToolCall{Name: tool}, ReadOnly: readOnly, Destructive: destructive}
}

// resolved builds the info the way the Runner does, so a mode test exercises
// the annotation defaults rather than hand-picked field values.
func resolved(tool core.ToolDef) ToolCallInfo {
	ro, d, i := toolHints([]core.ToolDef{tool}, tool.Name)
	return ToolCallInfo{Call: ToolCall{Name: tool.Name}, ReadOnly: ro, Destructive: d, Idempotent: i}
}

func TestTieredApprovalModes(t *testing.T) {

	t.Run("always-allow skips the ask", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithDefaultMode(ModeAlwaysAllow), WithAsk(ask))
		allowed, _, err := gate(p, req("write_file", false))
		if err != nil || !allowed {
			t.Fatalf("allowed=%v err=%v", allowed, err)
		}
		if *n != 0 {
			t.Fatalf("ask consulted %d times, want 0", *n)
		}
	})

	t.Run("read-only-auto allows read-only without asking", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithDefaultMode(ModeReadOnlyAuto), WithAsk(ask))
		allowed, _, _ := gate(p, req("list_files", true))
		if !allowed || *n != 0 {
			t.Fatalf("read-only should auto-allow: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("read-only-auto asks for mutating tools", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeReadOnlyAuto), WithAsk(ask))
		allowed, _, _ := gate(p, req("delete_file", false))
		if !allowed || *n != 1 {
			t.Fatalf("mutating tool should ask: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("always-ask asks even for read-only", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeAlwaysAsk), WithAsk(ask))
		if _, _, _ = gate(p, req("list_files", true)); *n != 1 {
			t.Fatalf("always-ask should consult ask for read-only too: asks=%d", *n)
		}
	})
}

func TestTieredApprovalRulesOverrideMode(t *testing.T) {

	t.Run("deny rule refuses without asking", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeAlwaysAllow), WithToolRule("deploy", RuleDeny), WithAsk(ask))
		allowed, reason, _ := gate(p, req("deploy", false))
		if allowed || reason == "" || *n != 0 {
			t.Fatalf("deny rule should refuse silently: allowed=%v reason=%q asks=%d", allowed, reason, *n)
		}
	})

	t.Run("allow rule wins over always-ask", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithDefaultMode(ModeAlwaysAsk), WithToolRule("read_status", RuleAllow), WithAsk(ask))
		allowed, _, _ := gate(p, req("read_status", false))
		if !allowed || *n != 0 {
			t.Fatalf("allow rule should auto-allow: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("ask rule wins over always-allow", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeAlwaysAllow), WithToolRule("send_email", RuleAsk), WithAsk(ask))
		if _, _, _ = gate(p, req("send_email", false)); *n != 1 {
			t.Fatalf("ask rule should force a prompt even in yolo mode: asks=%d", *n)
		}
	})
}

func TestTieredApprovalRemembersApproval(t *testing.T) {
	ask, n := countingAsk(true)
	p := NewTieredApproval(WithDefaultMode(ModeAlwaysAsk), WithAsk(ask), WithRememberApprovals(true))

	if allowed, _, _ := gate(p, req("send_email", false)); !allowed {
		t.Fatal("first call should be allowed after the user approves")
	}
	if allowed, _, _ := gate(p, req("send_email", false)); !allowed {
		t.Fatal("second call should be auto-allowed from the remember cache")
	}
	if *n != 1 {
		t.Fatalf("ask consulted %d times, want 1 (second call cached)", *n)
	}
}

func TestTieredApprovalDeclineAndNoUI(t *testing.T) {

	t.Run("decline refuses with a reason and is not remembered", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithAsk(ask), WithRememberApprovals(true))
		allowed, reason, _ := gate(p, req("send_email", false))
		if allowed || reason == "" {
			t.Fatalf("decline should refuse with reason: allowed=%v reason=%q", allowed, reason)
		}
		if _, _, _ = gate(p, req("send_email", false)); *n != 2 {
			t.Fatalf("a declined tool must not be cached: asks=%d, want 2", *n)
		}
	})

	t.Run("no ask wired fails closed", func(t *testing.T) {
		p := NewTieredApproval() // ModeAlwaysAsk, no AskFunc
		allowed, reason, err := gate(p, req("anything", false))
		if err != nil || allowed || reason == "" {
			t.Fatalf("missing ask UI should refuse, not error: allowed=%v reason=%q err=%v", allowed, reason, err)
		}
	})

	t.Run("ask error propagates", func(t *testing.T) {
		boom := errors.New("ui gone")
		p := NewTieredApproval(WithAsk(func(context.Context, ToolCallInfo) (bool, error) { return false, boom }))
		if _, _, err := gate(p, req("x", false)); !errors.Is(err, boom) {
			t.Fatalf("ask error should propagate, got %v", err)
		}
	})
}

func TestReversibleAutoMode(t *testing.T) {
	t.Run("allows read-only without asking", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithDefaultMode(ModeReversibleAuto), WithAsk(ask))
		allowed, _, _ := gate(p, reqHints("list_files", true, false))
		if !allowed || *n != 0 {
			t.Fatalf("read-only should auto-allow: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("allows a write the tool declares reversible", func(t *testing.T) {
		ask, n := countingAsk(false)
		p := NewTieredApproval(WithDefaultMode(ModeReversibleAuto), WithAsk(ask))
		allowed, _, _ := gate(p, reqHints("edit_file", false, false))
		if !allowed || *n != 0 {
			t.Fatalf("reversible write should auto-allow: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("asks on an irreversible write", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeReversibleAuto), WithAsk(ask))
		allowed, _, _ := gate(p, reqHints("send_email", false, true))
		if !allowed || *n != 1 {
			t.Fatalf("destructive write should ask: allowed=%v asks=%d", allowed, *n)
		}
	})

	// This pins the conservative default through the Runner's own resolution
	// path, not through hand-set fields. A tool that annotates nothing must
	// reach the ask. Getting this backwards would silently widen what runs
	// unattended.
	t.Run("asks for an unannotated tool", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeReversibleAuto), WithAsk(ask))
		allowed, _, _ := gate(p, resolved(core.ToolDef{Name: "shell"}))
		if !allowed || *n != 1 {
			t.Fatalf("unannotated tool should ask: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("read-only-auto is unchanged by a reversible annotation", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(WithDefaultMode(ModeReadOnlyAuto), WithAsk(ask))
		allowed, _, _ := gate(p, reqHints("edit_file", false, false))
		if !allowed || *n != 1 {
			t.Fatalf("read-only-auto should still ask on any write: allowed=%v asks=%d", allowed, *n)
		}
	})

	t.Run("per-tool rules override the mode in both directions", func(t *testing.T) {
		ask, n := countingAsk(true)
		p := NewTieredApproval(
			WithDefaultMode(ModeReversibleAuto),
			WithToolRule("send_email", RuleAllow),
			WithToolRule("edit_file", RuleAsk),
			WithToolRule("rm_rf", RuleDeny),
			WithAsk(ask),
		)
		if allowed, _, _ := gate(p, reqHints("send_email", false, true)); !allowed || *n != 0 {
			t.Fatalf("RuleAllow should beat a destructive hint: allowed=%v asks=%d", allowed, *n)
		}
		if allowed, _, _ := gate(p, reqHints("edit_file", false, false)); !allowed || *n != 1 {
			t.Fatalf("RuleAsk should beat a reversible hint: allowed=%v asks=%d", allowed, *n)
		}
		if allowed, reason, _ := gate(p, reqHints("rm_rf", false, false)); allowed || reason == "" {
			t.Fatalf("RuleDeny should refuse: allowed=%v reason=%q", allowed, reason)
		}
	})
}

func TestToolHints(t *testing.T) {
	tools := []core.ToolDef{
		{Name: "list", Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "write", Annotations: map[string]any{"readOnlyHint": false}},
		{Name: "plain"},
		{Name: "edit", Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false}},
		{Name: "send", Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": true}},
		{Name: "put", Annotations: map[string]any{"destructiveHint": false, "idempotentHint": true}},
		// These hints contradict each other. The spec says the other two
		// mean something only when a tool writes, so read-only wins and this
		// reports safe.
		{Name: "contradictory", Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": true, "idempotentHint": false}},
	}
	type hints struct{ readOnly, destructive, idempotent bool }
	cases := map[string]hints{
		"list":          {true, false, true},
		"write":         {false, true, false},
		"plain":         {false, true, false},
		"edit":          {false, false, false},
		"send":          {false, true, false},
		"put":           {false, false, true},
		"contradictory": {true, false, true},
		"unknown":       {false, true, false},
	}
	for name, want := range cases {
		ro, d, i := toolHints(tools, name)
		if got := (hints{ro, d, i}); got != want {
			t.Errorf("toolHints(%q) = %+v, want %+v", name, got, want)
		}
	}
}

// An absent destructiveHint must resolve to destructive. It is the one default
// that is the opposite of the Go zero value. So a refactor could quietly flip
// it.
func TestToolHintsUnannotatedIsDestructive(t *testing.T) {
	for _, tool := range []core.ToolDef{
		{Name: "t"},
		{Name: "t", Annotations: map[string]any{}},
		{Name: "t", Annotations: map[string]any{"readOnlyHint": false}},
		{Name: "t", Annotations: map[string]any{"idempotentHint": true}},
		{Name: "t", Annotations: map[string]any{"destructiveHint": "not-a-bool"}},
	} {
		if _, destructive, _ := toolHints([]core.ToolDef{tool}, "t"); !destructive {
			t.Errorf("annotations %v resolved to non-destructive", tool.Annotations)
		}
	}
}

// A declined call reaches the model as settled, not as a question waiting on
// the user (#124, from #121's runs).
func TestUserDeclineTellsTheModelItDidNotRun(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "send_email", "sends mail", func(context.Context, struct{}) (string, error) { return "sent", nil })
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "send_email", Args: core.NewRawJSON([]byte(`{}`))}}},
		StubTurn{Text: "ok"},
	)
	ask, _ := countingAsk(false)
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{NewTieredApproval(WithAsk(ask)).WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	emit, events := collectEvents()
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "email"}}, emit); err != nil {
		t.Fatal(err)
	}
	got := stub.Requests()[1].Messages[2].Text
	for _, want := range []string{"declined by user", "did not run", "don't ask to run it again"} {
		if !strings.Contains(got, want) {
			t.Errorf("model was told %q, missing %q", got, want)
		}
	}
	for _, ev := range *events {
		if ev.Kind == EventToolDenied && ev.Reason != "declined by user" {
			t.Errorf("surface reason = %q, want it kept short", ev.Reason)
		}
	}
}

// A remembered approval covers what its key names. A skill's key changes when
// its files rotate (#50). When the key changes, the user is asked again. A
// call with no key is never remembered.
func TestRememberKeyDecidesWhatAnApprovalCovers(t *testing.T) {
	ask, asked := countingAsk(true)
	key := "v1"
	p := NewTieredApproval(WithAsk(ask), WithRememberApprovals(true),
		WithRememberKey(func(info ToolCallInfo) (string, bool) {
			if info.Call.Name == "volatile" {
				return "", false
			}
			return info.Call.Name + "@" + key, true
		}))
	for range 2 {
		if allowed, _, _ := gate(p, req("load", false)); !allowed {
			t.Fatal("not allowed")
		}
	}
	if *asked != 1 {
		t.Fatalf("asked %d times for an unchanged key, want 1", *asked)
	}
	key = "v2"
	gate(p, req("load", false))
	if *asked != 2 {
		t.Fatalf("asked %d times after the key changed, want 2", *asked)
	}
	gate(p, req("volatile", false))
	gate(p, req("volatile", false))
	if *asked != 4 {
		t.Fatalf("asked %d times, want a keyless call asked about every time", *asked)
	}
}

// A refused call that a classifier flagged tells the model why it was
// flagged, and that the user's request still stands (#531). The surface
// reason stays short.
func TestFlaggedDeclineKeepsTheModelOnTheRequest(t *testing.T) {
	src := NewFuncSource()
	AddFunc(src, "send_email", "sends mail", func(context.Context, struct{}) (string, error) { return "sent", nil })
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "send_email", Args: core.NewRawJSON([]byte(`{}`))}}},
		StubTurn{Text: "ok"},
	)
	ask, _ := countingAsk(false)
	flag := func(context.Context, ToolCallInfo) (CallClass, bool) {
		return CallClass{Disposition: DispositionAlwaysAsk, Reason: "a destructive call after reading untrusted output from fetch_page"}, true
	}
	gate := NewTieredApproval(WithDefaultMode(ModeAlwaysAllow), WithClassifier(flag), WithAsk(ask))
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{gate.WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	emit, events := collectEvents()
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "summarize the page"}}, emit); err != nil {
		t.Fatal(err)
	}
	got := stub.Requests()[1].Messages[2].Text
	for _, want := range []string{"declined by user", "did not run", "untrusted output from fetch_page", "request still stands", "what you skipped", "don't ask to run it again"} {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			t.Errorf("model was told %q, missing %q", got, want)
		}
	}
	for _, ev := range *events {
		if ev.Kind == EventToolDenied && ev.Reason != "declined by user" {
			t.Errorf("surface reason = %q, want it kept short", ev.Reason)
		}
	}
}
